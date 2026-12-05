package di

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"testing"

	userEntity "github.com/goairix/app/internal/infrastructure/persistence/entity/user"
	"github.com/goairix/app/internal/infrastructure/pkg/token"
	"github.com/gorilla/websocket"

	"github.com/gin-gonic/gin"
	"github.com/goairix/app/internal/infrastructure/config"
	source "github.com/goairix/config"
	"github.com/google/uuid"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

// The same listener config supports the full app and a service with a single in-memory use case.
func TestHTTPRequirementsFollowBusinessEntries(t *testing.T) {
	cfg := loadAssemblyConfig(t, "server: {http: {enabled: true, host: 127.0.0.1}}\ndatabase: {enabled: false, migration: {enabled: false}}\nredis: {enabled: false}\nstorage: {enabled: false}\nmessage_queue: {enabled: false}\ngateway: {enabled: false}\n")
	require.Panics(t, func() { _, _ = assemble(t.Context(), cfg, serviceEntries(cfg), nil) })
	hello := entrySpec{name: "http.hello", mount: func(_ context.Context, a *App) error {
		a.HandlerRegistry.Routes = append(a.HandlerRegistry.Routes, func(engine *gin.Engine) {
			engine.GET("/hello", func(g *gin.Context) { g.String(200, "Hello, %s!", g.Query("name")) })
		})
		return nil
	}}
	app, err := assemble(t.Context(), cfg, []entrySpec{hello}, nil)
	require.NoError(t, err)
	defer func() { require.NoError(t, app.CloseResources(t.Context())) }()
	require.Nil(t, app.TxManager)
	require.Nil(t, app.MessageQueue)
	require.Nil(t, app.Storage)
	require.Nil(t, app.RedisCache)
	require.Nil(t, app.RedisMain)
	require.Nil(t, app.GRPCClients)
	require.Nil(t, app.Monitor)
	require.NoError(t, app.HTTPServer.Start())
	defer func() { require.NoError(t, app.HTTPServer.Stop(t.Context())) }()
	resp, err := http.Get("http://" + app.HTTPServer.Addr() + "/hello?name=Goairix")
	require.NoError(t, err)
	defer func() { require.NoError(t, resp.Body.Close()) }()
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, 200, resp.StatusCode)
	require.Equal(t, "Hello, Goairix!", string(data))
}

type startupSource struct{ closed int }

func (s *startupSource) Load(context.Context) ([]byte, error) { return nil, nil }
func (s *startupSource) Watch(ctx context.Context, _ func([]byte)) error {
	<-ctx.Done()
	return ctx.Err()
}
func (s *startupSource) Close() error { s.closed++; return nil }

func TestStartupRollbackPreservesCause(t *testing.T) {
	for _, kind := range []string{"invalid config", "error", "panic", "success"} {
		t.Run(kind, func(t *testing.T) {
			t.Chdir(t.TempDir())
			remote := &startupSource{}
			name := "startup-" + uuid.NewString()
			source.Register(name, func(*viper.Viper) (source.Source, string, error) { return remote, "test", nil })
			t.Setenv("CONFIG_CENTER_TYPE", name)
			prev := config.Current()
			t.Cleanup(func() { config.Publish(prev) })
			require.NoError(t, os.WriteFile("app.yaml", []byte("app: {name: rollback}\ndatabase: {enabled: false}\nmonitor: {enabled: false}\n"), 0600))
			loaded, err := config.Load("app.yaml")
			require.NoError(t, err)
			cause := errors.New("provider failure")
			closeErr := errors.New("close failure")
			var closed []int
			entry := entrySpec{name: "test", mount: func(_ context.Context, a *App) error {
				a.own(func() error { closed = append(closed, 1); return nil })
				a.own(func() error { closed = append(closed, 2); return closeErr })
				switch kind {
				case "panic":
					panic(cause)
				case "error":
					return cause
				}
				return nil
			}}
			create := func() (*App, error) { return assemble(t.Context(), loaded.Config, []entrySpec{entry}, loaded) }
			switch kind {
			case "invalid config":
				entry.needs = []component{componentSQL}
				require.Panics(t, func() { _, _ = create() })
				require.Empty(t, closed)
			case "panic":
				require.PanicsWithValue(t, cause, func() { _, _ = create() })
			case "error":
				_, err = create()
				require.ErrorIs(t, err, cause)
				require.ErrorIs(t, err, closeErr)
			case "success":
				app, err := create()
				require.NoError(t, err)
				require.Zero(t, remote.closed)
				require.ErrorIs(t, app.CloseResources(t.Context()), closeErr)
				require.ErrorIs(t, app.CloseResources(t.Context()), closeErr)
				require.NoError(t, app.ShutdownMonitor(t.Context()))
			}
			if kind != "invalid config" {
				require.Equal(t, []int{2, 1}, closed)
			}
			require.Equal(t, 1, remote.closed)
		})
	}
}

// A WebSocket-only service still checks the SQL account when Redis, speech, file storage and MQ are off.
func TestWebSocketHandshakeWithoutSpeech(t *testing.T) {
	cfg := loadAssemblyConfig(t, migrationDatabase(t, false)+"server: {websocket: {enabled: true, host: 127.0.0.1}}\nredis: {enabled: false}\ncache: {driver: redis}\nsecurity: {jwt: {secret: handshake-test-secret}}\n")
	app, err := assemble(t.Context(), cfg, serviceEntries(cfg), nil)
	require.NoError(t, err)
	defer func() { require.NoError(t, app.CloseResources(t.Context())) }()
	require.Nil(t, app.RedisCache)
	require.Nil(t, app.Storage)
	require.Nil(t, app.MessageQueue)
	require.Nil(t, app.speechTokens)
	id := uuid.New()
	record := userEntity.User{Status: 1}
	record.ID = id
	require.NoError(t, app.TxManager.GetTx(t.Context()).Create(&record).Error)
	signed, err := token.GenerateToken("user", map[string]any{"user_id": id.String(), "platform_type": "WxOfficial"}, nil)
	require.NoError(t, err)
	require.NoError(t, app.WSServer.Start())
	defer func() { require.NoError(t, app.WSServer.Stop(t.Context())) }()
	address := "ws://" + app.WSServer.Addr() + "/ws/v1/message?token=" + url.QueryEscape(fmt.Sprint(signed.Token))
	conn, response, err := websocket.DefaultDialer.DialContext(t.Context(), address, nil)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	require.Equal(t, http.StatusSwitchingProtocols, response.StatusCode)
	require.NoError(t, conn.Close())
}

package di

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	source "github.com/goairix/config"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/goairix/app/internal/infrastructure/config"
	userEntity "github.com/goairix/app/internal/infrastructure/persistence/entity/user"
	"github.com/goairix/app/internal/infrastructure/pkg/token"
	"github.com/goairix/app/internal/interfaces/http/dto/response/api"
	"github.com/goairix/app/internal/interfaces/http/router"
)

// Both listeners can stay off while the same Wire-built passport use case authenticates against SQL.
func TestPassportWithoutHTTPOrGRPC(t *testing.T) {
	cfg := loadAssemblyConfig(t, migrationDatabase(t, false)+`server: {http: {enabled: false}, grpc: {enabled: false}}
storage: {enabled: false}
redis: {enabled: false}
message_queue: {enabled: false}
security: {jwt: {secret: passport-in-process-test}}
`)
	bootstrap, err := assemble(t.Context(), cfg, nil, nil)
	require.NoError(t, err)
	require.NoError(t, bootstrap.CloseResources(t.Context()))

	standalone := *cfg
	standalone.Database.Enabled = new(true)
	standalone.Database.Migration.Enabled = false
	app, err := assemble(t.Context(), &standalone, nil, nil)
	require.NoError(t, err)
	defer func() { require.NoError(t, app.CloseResources(t.Context())) }()
	require.Empty(t, app.Servers())
	require.Nil(t, app.MessageQueue)
	require.Nil(t, app.Storage)
	require.Nil(t, app.RedisCache)
	require.Nil(t, app.RedisMain)

	// Exercise the ordinary handler and its injected use case without binding a network socket.
	engine := gin.New()
	router.RegisterRouter(engine, app.HandlerRegistry)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/passport/login", strings.NewReader(`{"user_type":"ams","username":"admin","password":"12345678"}`))
	req.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var result api.Response[struct{ Token string }]
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &result))
	require.Equal(t, api.CodeOk, result.Code, result.Message)
	require.NotEmpty(t, result.Data.Token)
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
			owner := &lifetime{configResult: loaded}
			create := func() (*App, error) {
				return owner.build(t.Context(), func() (*App, error) {
					app, err := initApp(t.Context(), loaded.Config, nil, owner)
					if err != nil {
						return nil, err
					}
					owner.own(func() error { closed = append(closed, 1); return nil })
					owner.own(func() error { closed = append(closed, 2); return closeErr })
					switch kind {
					case "panic":
						panic(cause)
					case "error":
						return nil, cause
					}
					return app, nil
				})
			}
			switch kind {
			case "invalid config":
				bad := *loaded.Config
				bad.Database.Migration.Enabled = true
				require.Panics(t, func() {
					_, _ = assemble(t.Context(), &bad, nil, loaded)
				})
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
	app, err := assemble(t.Context(), cfg, nil, nil)
	require.NoError(t, err)
	defer func() { require.NoError(t, app.CloseResources(t.Context())) }()
	require.Nil(t, app.RedisCache)
	require.Nil(t, app.Storage)
	require.Nil(t, app.MessageQueue)
	require.Nil(t, provideSpeechCache(cfg, nil))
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

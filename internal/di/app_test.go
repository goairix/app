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

// assemble injects a test configuration directly into the production Wire graph.
func assemble(ctx context.Context, cfg *config.Config, targets []string) (*App, error) {
	owner := &lifetime{}
	return owner.build(ctx, func() (*App, error) { return initApp(ctx, cfg, targets, owner) })
}

// Both listeners can stay off while the same Wire-built passport use case authenticates against SQL.
func TestPassportWithoutHTTPOrGRPC(t *testing.T) {
	cfg := loadAssemblyConfig(
		t,
		migrationDatabase(t, false)+`server: {http: {enabled: false}, grpc: {enabled: false}}
storage: {enabled: false}
redis: {enabled: false}
message_queue: {enabled: false}
security: {jwt: {secret: passport-in-process-test}}
`,
	)
	bootstrap, err := assemble(t.Context(), cfg, nil)
	require.NoError(t, err)
	require.NoError(t, bootstrap.CloseResources(t.Context()))

	standalone := *cfg
	standalone.Database.Enabled = new(true)
	standalone.Database.Migration.Enabled = false
	app, err := assemble(t.Context(), &standalone, nil)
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
	req := httptest.NewRequest(
		http.MethodPost,
		"/v1/passport/login",
		strings.NewReader(`{"user_type":"ams","username":"admin","password":"12345678"}`),
	)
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

func (s *startupSource) Close() error {
	s.closed++
	return nil
}

// TestInitAppConfigLifetime exercises acquisition and release through the real startup entry point.
func TestInitAppConfigLifetime(t *testing.T) {
	for _, tc := range []struct{ name, settings string }{
		{
			"watch",
			"",
		},
		{
			"failed provider",
			"storage: {enabled: true, driver: invalid}",
		},
		{
			"invalid configuration",
			"server: {event: {enabled: true}}",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			remote := &startupSource{}
			name := "startup-" + uuid.NewString()
			source.Register(
				name,
				func(*viper.Viper) (source.Source, string, error) { return remote, "test", nil },
			)
			t.Setenv("CONFIG_CENTER_TYPE", name)
			prev := config.Current()
			t.Cleanup(func() { config.Publish(prev) })
			require.NoError(t, os.Mkdir("configs", 0700))
			settings := "app: {name: rollback}\n" +
				"database: {enabled: false}\n" +
				"monitor: {enabled: false}\n" +
				"message_queue: {enabled: false}\n" + tc.settings
			require.NoError(t, os.WriteFile("configs/config.yaml", []byte(settings), 0600))

			switch tc.name {
			case "watch":
				app, err := InitApp(t.Context())
				require.NoError(t, err)
				require.Zero(t, remote.closed)
				require.NoError(t, app.StartConfigWatcher(t.Context()))
				require.NoError(t, app.CloseResources(t.Context()))
				require.NoError(t, app.CloseResources(t.Context()))
			case "failed provider":
				app, err := InitApp(t.Context())
				require.Nil(t, app)
				require.ErrorContains(t, err, "unknown storage driver")
			case "invalid configuration":
				require.PanicsWithError(
					t,
					"event.file_uploaded requires message_queue.enabled",
					func() { _, _ = InitApp(t.Context()) },
				)
			}
			require.Equal(t, 1, remote.closed)
		})
	}
}

func TestInitAppSelectsOnlyRequiredDownstreams(t *testing.T) {
	t.Chdir(t.TempDir())
	previous := config.Current()
	t.Cleanup(func() { config.Publish(previous) })
	const settings = `app: {name: target-test}
monitor: {enabled: false}
grpc_client:
  targets:
    idle: {mode: fixed, address: invalid}
    required: {mode: fixed, address: '127.0.0.1:9000'}
`
	require.NoError(t, os.Mkdir("configs", 0700))
	require.NoError(t, os.WriteFile("configs/config.yaml", []byte(settings), 0600))

	app, err := InitApp(t.Context())
	require.NoError(t, err)
	require.NotNil(t, app.GRPCClients)
	require.Nil(t, app.GRPCClients.Conn("idle"))
	require.Nil(t, app.GRPCClients.Conn("required"))
	// Lazy Dial opens required without touching invalid idle targets.
	conn, err := app.GRPCClients.Dial("required")
	require.NoError(t, err)
	require.NotNil(t, conn)
	require.Equal(t, conn, app.GRPCClients.Conn("required"))
	require.Nil(t, app.GRPCClients.Conn("idle"))
	require.NoError(t, app.CloseResources(t.Context()))

	app, err = InitAppWithTargets(t.Context(), []string{"required"})
	require.NoError(t, err)
	defer func() { require.NoError(t, app.CloseResources(t.Context())) }()
	require.NotNil(t, app.GRPCClients)
	require.NotNil(t, app.GRPCClients.Conn("required"))
	require.Nil(t, app.GRPCClients.Conn("idle"))
}

func TestStartupRollbackPreservesCause(t *testing.T) {
	for _, kind := range []string{"error", "panic", "success"} {
		t.Run(kind, func(t *testing.T) {
			cause := errors.New("provider failure")
			closeErr := errors.New("close failure")
			var closed []int
			owner := &lifetime{}
			create := func() (*App, error) {
				return owner.build(t.Context(), func() (*App, error) {
					owner.own(func() error {
						closed = append(closed, 1)
						return nil
					})
					owner.own(func() error {
						closed = append(closed, 2)
						return closeErr
					})
					switch kind {
					case "panic":
						panic(cause)
					case "error":
						return nil, cause
					}
					return &App{lifetime: owner}, nil
				})
			}
			switch kind {
			case "panic":
				require.PanicsWithValue(t, cause, func() { _, _ = create() })
			case "error":
				_, err := create()
				require.ErrorIs(t, err, cause)
				require.ErrorIs(t, err, closeErr)
			case "success":
				app, err := create()
				require.NoError(t, err)
				require.Empty(t, closed)
				require.ErrorIs(t, app.CloseResources(t.Context()), closeErr)
				require.ErrorIs(t, app.CloseResources(t.Context()), closeErr)
			}
			require.Equal(t, []int{2, 1}, closed)
		})
	}
}

// A WebSocket-only service still checks the SQL account when Redis, speech, file storage and MQ are off.
func TestWebSocketHandshakeWithoutSpeech(t *testing.T) {
	const websocketSettings = "server: {websocket: {enabled: true, host: 127.0.0.1}}\n" +
		"redis: {enabled: false}\n" +
		"cache: {driver: redis}\n" +
		"security: {jwt: {secret: handshake-test-secret}}\n"
	cfg := loadAssemblyConfig(t, migrationDatabase(t, false)+websocketSettings)
	app, err := assemble(t.Context(), cfg, nil)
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
	signed, err := token.GenerateToken(
		"user",
		map[string]any{"user_id": id.String(), "platform_type": "WxOfficial"},
		nil,
	)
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

func TestConfigUpdateKeepsPendingResourceChangesAcrossSnapshots(t *testing.T) {
	previous := config.Current()
	t.Cleanup(func() { config.Publish(previous) })
	startup := &config.Config{}
	app := &App{Config: startup}
	next := *startup
	next.Security.JWT.Secret = "rotated"
	next.ThirdParty.Wx.MiniProgram.AppId = "new-app"
	next.ThirdParty.Wx.MiniProgram.Secret = "new-wx-secret"
	next.Server.HTTP.Port = 1234
	next.Redis.Cache.KeyPrefix = "new-prefix"
	keys, err := app.applyConfig(&next)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"server.http.port", "redis.cache.key_prefix"}, keys)
	require.Equal(t, "rotated", config.Current().Security.JWT.Secret)
	require.Equal(t, "new-app", config.Current().ThirdParty.Wx.MiniProgram.AppId)

	reverted := next
	reverted.Server.HTTP.Port = startup.Server.HTTP.Port
	keys, err = app.applyConfig(&reverted)
	require.NoError(t, err)
	require.Equal(t, []string{"redis.cache.key_prefix"}, keys)
	restored := reverted
	restored.Redis.Cache.KeyPrefix = startup.Redis.Cache.KeyPrefix
	keys, err = app.applyConfig(&restored)
	require.NoError(t, err)
	require.Empty(t, keys)
}

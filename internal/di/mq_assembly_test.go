package di

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/goairix/app/internal/di/provider"
	fileEvent "github.com/goairix/app/internal/domain/file/event"
	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/event"
)

func TestMemoryQueueUpgradeThroughAssembly(t *testing.T) {
	probe, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer func() { require.NoError(t, probe.Close()) }()
	for _, tc := range []struct {
		name, enabledYAML string
		envOff, wantMQ    bool
	}{
		{name: "omitted"},
		{
			name:        "disabled",
			enabledYAML: "  enabled: false\n",
		},
		{
			name:        "enabled",
			enabledYAML: "  enabled: true\n",
			wantMQ:      true,
		},
		{
			name:        "environment disables queue",
			enabledYAML: "  enabled: true\n",
			envOff:      true,
		},
	} {
		for _, consumer := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/consumer=%t", tc.name, consumer), func(t *testing.T) {
				settings := fmt.Sprintf(
					`server: {event: {enabled: %t, driver: mq}}
database: {enabled: false, migration: {enabled: false}}
storage: {enabled: false}
redis: {enabled: false, mq: {host: 127.0.0.1, port: "%[2]d"}}
message_queue:
  driver: memory
  amqp: {host: 127.0.0.1, port: "%[2]d"}
%[3]s`,
					consumer,
					probe.Addr().(*net.TCPAddr).Port,
					tc.enabledYAML,
				)
				cfg := loadAssemblyConfig(t, settings)
				if tc.envOff {
					t.Setenv("MQ_ENABLED", "false")
					var err error
					cfg, err = config.LoadConfig("config.yaml")
					require.NoError(t, err)
				}
				require.Equal(t, tc.wantMQ, cfg.MessageQueue.Enabled)
				if consumer && !tc.wantMQ {
					require.PanicsWithError(
						t,
						"event.file_uploaded requires message_queue.enabled",
						func() {
							_, _ = assemble(t.Context(), cfg, nil)
						},
					)
					return
				}
				app, err := assemble(t.Context(), cfg, nil)
				require.NoError(t, err)
				defer func() { require.NoError(t, app.CloseResources(t.Context())) }()
				if !consumer {
					if tc.wantMQ {
						require.NotNil(t, app.MessageQueue)
						bus := provider.ProvideEventBus(app.MessageQueue)
						msg := event.NewEvent("background", "message")
						require.NoError(t, bus.PublishEvent(t.Context(), msg))
					} else {
						require.Nil(t, app.MessageQueue)
					}
					require.Nil(t, app.EventServer)
					return
				}
				require.NotNil(t, app.EventServer)
				require.NotNil(t, app.MessageQueue)
				require.NoError(t, app.EventServer.Start())
				defer func() { require.NoError(t, app.EventServer.Stop(t.Context())) }()

				id := uuid.New()
				const filename = "mq-upgrade.txt"
				payload := fileEvent.FileUploaded{
					FileID:   id,
					FileName: filename,
					FilePath: filename,
					FileSize: 42,
				}
				msg := event.NewDomainEvent(
					fileEvent.FileUploadedEventType,
					id.String(),
					"file",
					payload,
				)
				bus := provider.ProvideEventBus(app.MessageQueue)
				require.NoError(t, bus.PublishEvent(t.Context(), msg))
				require.Eventually(
					t,
					func() bool {
						path := filepath.Join(config.LogPath, cfg.App.Name+".log")
						log, err := os.ReadFile(path)
						return err == nil &&
							strings.Contains(string(log), `"msg":"文件已上传"`) &&
							strings.Contains(string(log), filename)
					},
					3*time.Second,
					10*time.Millisecond,
				)
			})
		}
	}
	assertNoDial(t, probe)
}

// A broker-backed consumer must not acquire the application's main or cache Redis role.
func TestBrokerOnlyAssembly(t *testing.T) {
	for _, tc := range []struct{ driver, endpoint string }{
		{
			"amqp",
			"APP_TEST_AMQP_ADDR",
		},
		{
			"redis",
			"APP_TEST_REDIS_ADDR",
		},
	} {
		t.Run(tc.driver, func(t *testing.T) {
			endpoint := os.Getenv(tc.endpoint)
			if endpoint == "" {
				t.Skip("requires " + tc.endpoint)
			}
			host, port, err := net.SplitHostPort(endpoint)
			require.NoError(t, err)
			settings := fmt.Sprintf(
				`server: {event: {enabled: true}}
database: {enabled: false, migration: {enabled: false}}
redis: {enabled: %t, main: {mode: unused}, cache: {mode: unused}, mq: {host: %q, port: %q}}
message_queue: {enabled: true, driver: %q, amqp: {host: %q, port: %q, username: guest, password: guest}}
`,
				tc.driver == "redis",
				host,
				port,
				tc.driver,
				host,
				port,
			)
			cfg := loadAssemblyConfig(t, settings)
			a, err := assemble(t.Context(), cfg, nil)
			require.NoError(t, err)
			defer func() { require.NoError(t, a.CloseResources(t.Context())) }()
			require.NotNil(t, a.MessageQueue)
			require.Nil(t, a.RedisMain)
			require.Nil(t, a.RedisCache)
			require.Nil(t, a.TxManager)
			require.NoError(t, a.EventServer.Start())
			require.NoError(t, a.EventServer.Stop(t.Context()))
		})
	}
}

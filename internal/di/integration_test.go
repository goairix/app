package di

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/goairix/rpc/metadata"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	filev1 "github.com/goairix/app/api/generated/go/proto/file/v1"
	"github.com/goairix/app/internal/di/provider"
	"github.com/goairix/app/internal/infrastructure/config"
	fileEntity "github.com/goairix/app/internal/infrastructure/persistence/entity/file"
)

// Read the same YAML and publish the same snapshot as production startup.
func loadAssemblyConfig(t *testing.T, yaml string) *config.Config {
	t.Helper()
	t.Chdir(t.TempDir())
	// Shell overrides must never redirect the migration into a developer's database.
	for _, key := range []string{
		"MAIN_DB_HOST",
		"MAIN_DB_PORT",
		"MAIN_DB_USERNAME",
		"MAIN_DB_PASSWORD",
		"MAIN_DB_DATABASE",
		"DATABASE_ENABLED",
		"MQ_ENABLED",
		"MQ_DRIVER",
		"MONITOR_ENABLED",
		"GRPC_ETCD_ADDR",
		"GRPC_ETCD_PREFIX",
		"GRPC_ETCD_ENABLED",
		"GRPC_ETCD_TLS",
		"GRPC_ETCD_USERNAME",
		"GRPC_ETCD_PASSWORD",
		"SERVER_HTTP_ENABLED",
		"SERVER_GRPC_ENABLED",
		"SERVER_WEBSOCKET_ENABLED",
		"SERVER_HEALTH_ENABLED",
		"SERVER_EVENT_ENABLED",
		"GATEWAY_ENABLED",
		"APP_NAME",
	} {
		t.Setenv(key, "")
		require.NoError(t, os.Unsetenv(key))
	}
	t.Setenv("CONFIG_CENTER_TYPE", "static")
	previous := config.Current()
	t.Cleanup(func() { config.Publish(previous) })
	data := []byte("app: {name: assembly}\nmonitor: {enabled: false}\n" + yaml)
	require.NoError(t, os.WriteFile("config.yaml", data, 0600))
	cfg, err := config.LoadConfig("config.yaml")
	require.NoError(t, err)
	return cfg
}

func TestOutboundClientWithoutGRPCServer(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	var calls atomic.Int32
	countCalls := func(
		ctx context.Context,
		req any,
		_ *grpc.UnaryServerInfo,
		handler grpc.UnaryHandler,
	) (any, error) {
		calls.Add(1)
		return handler(ctx, req)
	}
	server := grpc.NewServer(grpc.UnaryInterceptor(countCalls))
	healthpb.RegisterHealthServer(server, health.NewServer())
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		require.NoError(t, <-done)
	})
	for _, mode := range []string{"fixed", "discovery", "missing", "unused"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			svcName := "grpc.health.v1.Health"
			probe, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, probe.Close()) })
			etcd, targets := probe.Addr().String(), "{}"
			switch mode {
			case "discovery":
				etcd = os.Getenv("CONFIG_TEST_ETCD_ENDPOINT")
				if etcd == "" {
					t.Skip("requires CONFIG_TEST_ETCD_ENDPOINT")
				}
				targets = fmt.Sprintf("{accounts: {mode: discovery, service_name: %q}}", svcName)
			case "fixed":
				targets = fmt.Sprintf("{accounts: {mode: fixed, address: %q}}", listener.Addr())
			}
			settings := fmt.Sprintf(
				"grpc_client: {targets: %s}\n"+
					"etcd: {grpc: {enabled: false, key_prefix: %q, addr: %q}}\n",
				targets,
				"/test-outbound/"+uuid.NewString(),
				etcd,
			)
			cfg := loadAssemblyConfig(t, settings)
			if mode == "discovery" {
				publishCfg := *cfg
				publishCfg.Server.GRPC.Enabled = true
				on := true
				publishCfg.Etcd.GRPC.Enabled = &on
				pub, err := provider.NewPublications(ctx, &publishCfg)
				require.NoError(t, err)
				defer func() { require.NoError(t, pub.Withdraw(ctx)) }()
				err = pub.PublishGRPC(
					ctx,
					listener.Addr().String(),
					[]metadata.ServiceRegisterMetadata{{ServiceName: svcName}},
					nil,
				)
				require.NoError(t, err)
			}
			requested := []string{"accounts"}
			if mode == "missing" {
				_, err := resolveComponents(cfg, requested)
				require.ErrorContains(t, err, "grpc_client.targets.accounts")
				require.PanicsWithError(
					t,
					err.Error(),
					func() { _, _ = assemble(ctx, cfg, requested) },
				)
				return
			}
			if mode == "unused" {
				requested = nil
			}
			app, err := assemble(ctx, cfg, requested)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, app.CloseResources(context.Background())) })
			require.Nil(t, app.GRPCServer)
			if mode != "unused" {
				conn := app.GRPCClients.Conn("accounts")
				client := healthpb.NewHealthClient(conn)
				before := calls.Load()
				response, err := client.Check(
					ctx,
					&healthpb.HealthCheckRequest{},
					grpc.WaitForReady(true),
				)
				require.NoError(t, err)
				require.Equal(t, healthpb.HealthCheckResponse_SERVING, response.GetStatus())
				require.Equal(t, before+1, calls.Load())
				require.NoError(t, app.CloseResources(ctx))
				require.Equal(t, connectivity.Shutdown, conn.GetState())
			}
			if mode != "discovery" {
				assertNoDial(t, probe)
			}
		})
	}
}

func assertNoDial(t *testing.T, probe *net.TCPListener) {
	t.Helper()
	require.NoError(t, probe.SetDeadline(time.Now().Add(40*time.Millisecond)))
	conn, err := probe.Accept()
	if conn != nil {
		_ = conn.Close()
		t.Fatal("unexpected external dial")
	}
	require.ErrorIs(t, err, os.ErrDeadlineExceeded)
}

// Each run uses a newly created database so existing service tables and users stay isolated.
func migrationDatabase(t *testing.T, broken bool) string {
	t.Helper()
	dsn := os.Getenv("APP_TEST_MIGRATION_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires APP_TEST_MIGRATION_POSTGRES_DSN with CREATE DATABASE privilege")
	}
	ctx := t.Context()
	settings, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	admin, err := pgx.ConnectConfig(ctx, settings)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, admin.Close(context.Background())) })
	name := "app_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err = admin.Exec(ctx, "CREATE DATABASE "+name)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)")
		require.NoError(t, err)
	})
	settings.Database = name
	fixture, err := pgx.ConnectConfig(ctx, settings)
	require.NoError(t, err)
	defer func() { require.NoError(t, fixture.Close(context.Background())) }()
	if broken {
		_, err = fixture.Exec(ctx, "CREATE TABLE migrations (invalid_column integer)")
	} else {
		// Account/file tables reference this deployment-supplied default.
		// These scenarios only insert an administrator with a numeric ID.
		_, err = fixture.Exec(
			ctx,
			`CREATE FUNCTION uuid_generate_v7() RETURNS uuid LANGUAGE plpgsql AS $$
			BEGIN RAISE EXCEPTION 'UUID default called by migration fixture'; END $$`,
		)
	}
	require.NoError(t, err)
	return fmt.Sprintf(
		"database: {driver: postgres, host: %q, port: %d, username: %q, "+
			"password: %q, database: %q, migration: {enabled: true}}\n",
		settings.Host,
		settings.Port,
		settings.User,
		settings.Password,
		name,
	)
}

func TestMigrationAndConsumerAssembly(t *testing.T) {
	for _, kind := range []string{"consumer", "consumer-and-sql", "broken-migration", "disabled"} {
		t.Run(kind, func(t *testing.T) {
			const consumer = "server: {event: {enabled: true}}\n" +
				"message_queue: {enabled: true, driver: memory}\n"
			if kind == "disabled" {
				probe, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
				require.NoError(t, err)
				defer func() { require.NoError(t, probe.Close()) }()
				host, port, err := net.SplitHostPort(probe.Addr().String())
				require.NoError(t, err)
				database := fmt.Sprintf(
					"database: {driver: postgres, host: %q, port: %s, "+
						"migration: {enabled: false}}\n",
					host,
					port,
				)
				cfg := loadAssemblyConfig(t, consumer+database)
				app, err := assemble(t.Context(), cfg, nil)
				require.NoError(t, err)
				defer func() { require.NoError(t, app.CloseResources(t.Context())) }()
				require.Nil(t, app.TxManager)
				require.NoError(t, app.EventServer.Start())
				require.NoError(t, app.EventServer.Stop(t.Context()))
				assertNoDial(t, probe)
				return
			}
			cfg := loadAssemblyConfig(t, consumer+migrationDatabase(t, kind == "broken-migration"))
			if kind == "consumer-and-sql" {
				on := true
				cfg.Database.Enabled = &on
			}
			app, err := assemble(t.Context(), cfg, nil)
			if kind == "broken-migration" {
				require.ErrorContains(t, err, migrationSetting)
				require.Nil(t, app)
				// The failed pool must release every connection to the temporary database.
				admin, err := pgx.Connect(t.Context(), os.Getenv("APP_TEST_MIGRATION_POSTGRES_DSN"))
				require.NoError(t, err)
				defer func() { require.NoError(t, admin.Close(context.Background())) }()
				require.EventuallyWithT(
					t,
					func(c *assert.CollectT) {
						row := admin.QueryRow(
							t.Context(),
							"SELECT COUNT(*) FROM pg_stat_activity WHERE datname = $1",
							cfg.Database.Database,
						)
						var count int
						require.NoError(c, row.Scan(&count))
						require.Zero(c, count)
					},
					3*time.Second,
					20*time.Millisecond,
				)
			} else {
				require.NoError(t, err)
				defer func() { require.NoError(t, app.CloseResources(t.Context())) }()
				pool, err := app.TxManager.GetTx(t.Context()).DB()
				require.NoError(t, err)
				row := pool.QueryRowContext(
					t.Context(),
					"SELECT COUNT(*) FROM ams_admin WHERE username = 'admin'",
				)
				var count int
				require.NoError(t, row.Scan(&count))
				require.Equal(t, 1, count)
				require.NoError(t, app.EventServer.Start())
				require.NoError(t, app.EventServer.Stop(t.Context()))
			}
			data, err := os.ReadFile(filepath.Join(config.LogPath, "assembly.log"))
			require.NoError(t, err)
			logs := string(data)
			require.Equal(t, 1, strings.Count(logs, "开始数据库迁移"))
			if kind == "broken-migration" {
				require.NotContains(t, logs, "开始填充初始数据")
				require.NotContains(t, logs, "Starting event consumer service")
			} else {
				require.Equal(t, 1, strings.Count(logs, "开始填充初始数据"))
				migrated := strings.Index(logs, "数据库迁移完成")
				seeded := strings.Index(logs, "初始数据填充完成")
				started := strings.Index(logs, "Starting event consumer service")
				require.NotEqual(t, -1, migrated)
				require.Less(t, migrated, seeded)
				require.Less(t, seeded, started)
			}
		})
	}
}

// A standalone file RPC uses its wired repository and storage without constructing the HTTP upload graph.
func TestFileGRPCWithoutHTTPOrMQ(t *testing.T) {
	cfg := loadAssemblyConfig(
		t,
		migrationDatabase(t, false)+`server: {grpc: {enabled: true, host: 127.0.0.1, port: 0}}
storage: {enabled: true, driver: local, local: {root_path: uploads, multipart_storage: file}}
message_queue: {enabled: false}
redis: {enabled: false}
`,
	)
	app, err := assemble(t.Context(), cfg, nil)
	require.NoError(t, err)
	defer func() { require.NoError(t, app.CloseResources(t.Context())) }()
	require.Nil(t, app.HTTPServer)
	require.Nil(t, app.MessageQueue)
	require.Nil(t, app.RedisMain)
	require.Nil(t, app.RedisCache)
	row := fileEntity.File{
		Name:      "report.pdf",
		Path:      "reports/report.pdf",
		MediaType: 4,
	}
	row.ID = uuid.New()
	require.NoError(t, app.TxManager.GetTx(t.Context()).Create(&row).Error)

	require.NoError(t, app.GRPCServer.Start())
	defer func() { require.NoError(t, app.GRPCServer.Stop(t.Context())) }()
	conn, err := grpc.NewClient(app.GRPCServer.Addr(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	res, err := filev1.NewFileServiceClient(conn).FileInfo(ctx, &filev1.FileInfoRequest{Id: row.ID.String()})
	require.NoError(t, err)
	require.Equal(t, row.ID.String(), res.GetFile().GetId())
	require.Equal(t, row.Name, res.GetFile().GetName())
}

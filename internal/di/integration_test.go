package di

import (
	"context"
	"database/sql"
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
	for _, key := range []string{"MAIN_DB_HOST", "MAIN_DB_PORT", "MAIN_DB_USERNAME", "MAIN_DB_PASSWORD", "MAIN_DB_DATABASE", "DATABASE_ENABLED", "MQ_ENABLED", "MQ_DRIVER", "MONITOR_ENABLED", "GRPC_ETCD_ADDR", "GRPC_ETCD_PREFIX", "GRPC_ETCD_ENABLED", "GRPC_ETCD_TLS", "GRPC_ETCD_USERNAME", "GRPC_ETCD_PASSWORD", "SERVER_HTTP_ENABLED", "SERVER_GRPC_ENABLED", "SERVER_WEBSOCKET_ENABLED", "SERVER_HEALTH_ENABLED", "SERVER_EVENT_ENABLED", "GATEWAY_ENABLED", "APP_NAME"} {
		t.Setenv(key, "")
		require.NoError(t, os.Unsetenv(key))
	}
	t.Setenv("CONFIG_CENTER_TYPE", "static")
	previous := config.Current()
	t.Cleanup(func() { config.Publish(previous) })
	require.NoError(t, os.WriteFile("config.yaml", []byte("app: {name: assembly}\nmonitor: {enabled: false}\n"+yaml), 0600))
	cfg, err := config.LoadConfig("config.yaml")
	require.NoError(t, err)
	return cfg
}

func TestOutboundApplicationEntry(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	var calls atomic.Int32
	server := grpc.NewServer(grpc.UnaryInterceptor(func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		calls.Add(1)
		return handler(ctx, req)
	}))
	healthpb.RegisterHealthServer(server, health.NewServer())
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() { server.Stop(); require.NoError(t, <-done) })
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
			cfg := loadAssemblyConfig(t, fmt.Sprintf("grpc_client: {targets: %s}\netcd: {grpc: {enabled: false, key_prefix: %q, addr: %q}}\n", targets, "/test-outbound/"+uuid.NewString(), etcd))
			if mode == "discovery" {
				publishCfg := *cfg
				publishCfg.Server.GRPC.Enabled = true
				on := true
				publishCfg.Etcd.GRPC.Enabled = &on
				pub, err := provider.NewPublications(ctx, &publishCfg)
				require.NoError(t, err)
				defer func() { require.NoError(t, pub.Withdraw(ctx)) }()
				require.NoError(t, pub.PublishGRPC(ctx, listener.Addr().String(), []metadata.ServiceRegisterMetadata{{ServiceName: svcName}}, nil))
			}
			var conn *grpc.ClientConn
			var client healthpb.HealthClient
			entries := []entrySpec{{name: "status.lookup", targets: []string{"accounts"}, mount: func(_ context.Context, app *App) error {
				conn = app.GRPCClients.Conn("accounts")
				client = healthpb.NewHealthClient(conn)
				return nil
			}}}
			if mode == "missing" {
				_, err := resolveComponents(cfg, entries)
				require.ErrorContains(t, err, "status.lookup")
				require.ErrorContains(t, err, "grpc_client.targets.accounts")
				require.PanicsWithError(t, err.Error(), func() { _, _ = assemble(ctx, cfg, entries, nil) })
				return
			}
			if mode == "unused" {
				entries = nil
			}
			app, err := assemble(ctx, cfg, entries, nil)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, app.CloseResources(context.Background())) })
			require.Nil(t, app.GRPCServer)
			if mode != "unused" {
				before := calls.Load()
				response, err := client.Check(ctx, &healthpb.HealthCheckRequest{}, grpc.WaitForReady(true))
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
		// Account/file tables reference this deployment-supplied default. These scenarios only insert an administrator with a numeric ID.
		_, err = fixture.Exec(ctx, `CREATE FUNCTION uuid_generate_v7() RETURNS uuid LANGUAGE plpgsql AS $$
			BEGIN RAISE EXCEPTION 'UUID default called by migration fixture'; END $$`)
	}
	require.NoError(t, err)
	return fmt.Sprintf("database: {driver: postgres, host: %q, port: %d, username: %q, password: %q, database: %q, migration: {enabled: true}}\n", settings.Host, settings.Port, settings.User, settings.Password, name)
}

func TestMigrationAndConsumerAssembly(t *testing.T) {
	for _, kind := range []string{"consumer", "consumer-and-sql", "broken-migration", "disabled"} {
		t.Run(kind, func(t *testing.T) {
			const consumer = "server: {event: {enabled: true}}\nmessage_queue: {enabled: true, driver: memory}\n"
			if kind == "disabled" {
				probe, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
				require.NoError(t, err)
				defer func() { require.NoError(t, probe.Close()) }()
				host, port, err := net.SplitHostPort(probe.Addr().String())
				require.NoError(t, err)
				cfg := loadAssemblyConfig(t, consumer+fmt.Sprintf("database: {driver: postgres, host: %q, port: %s, migration: {enabled: false}}\n", host, port))
				app, err := assemble(t.Context(), cfg, serviceEntries(cfg), nil)
				require.NoError(t, err)
				defer func() { require.NoError(t, app.CloseResources(t.Context())) }()
				require.Nil(t, app.TxManager)
				require.NoError(t, app.EventServer.Start())
				require.NoError(t, app.EventServer.Stop(t.Context()))
				assertNoDial(t, probe)
				return
			}
			cfg := loadAssemblyConfig(t, consumer+migrationDatabase(t, kind == "broken-migration"))
			entries := serviceEntries(cfg)
			var pool *sql.DB
			// Capture the real pool at the same boundary where a migration failure transfers ownership to rollback.
			require.Equal(t, "database.migration.enabled", entries[0].name)
			migrate := entries[0].mount
			entries[0].mount = func(ctx context.Context, app *App) error {
				var err error
				pool, err = app.TxManager.GetTx(ctx).DB()
				if err != nil {
					return err
				}
				return migrate(ctx, app)
			}
			if kind == "consumer-and-sql" {
				entries = append(entries, entrySpec{name: "check seed", needs: []component{componentSQL}, mount: func(ctx context.Context, app *App) error {
					reused, err := app.TxManager.GetTx(ctx).DB()
					if err != nil {
						return err
					}
					require.Same(t, pool, reused)
					var count int
					err = reused.QueryRowContext(ctx, "SELECT COUNT(*) FROM ams_admin WHERE username = 'admin'").Scan(&count)
					if err != nil {
						return err
					}
					require.Equal(t, 1, count)
					return nil
				}})
			}
			mounted := false
			if kind == "broken-migration" {
				// The event entry follows migration and must remain unmounted after a real SQL error.
				require.Equal(t, "event.file_uploaded", entries[1].name)
				event := entries[1].mount
				entries[1].mount = func(ctx context.Context, app *App) error { mounted = true; return event(ctx, app) }
			}
			app, err := assemble(t.Context(), cfg, entries, nil)
			if kind == "broken-migration" {
				require.False(t, mounted)
				require.Error(t, err)
				require.Nil(t, app)
				require.NotNil(t, pool)
				require.ErrorContains(t, pool.PingContext(t.Context()), "closed")
			} else {
				require.NoError(t, err)
				defer func() { require.NoError(t, app.CloseResources(t.Context())) }()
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
				migrated, seeded, started := strings.Index(logs, "数据库迁移完成"), strings.Index(logs, "初始数据填充完成"), strings.Index(logs, "Starting event consumer service")
				require.NotEqual(t, -1, migrated)
				require.Less(t, migrated, seeded)
				require.Less(t, seeded, started)
			}
		})
	}
}

// A standalone file RPC uses its wired repository and storage without constructing the HTTP upload graph.
func TestFileGRPCWithoutHTTPOrMQ(t *testing.T) {
	cfg := loadAssemblyConfig(t, migrationDatabase(t, false)+`server: {grpc: {enabled: true, host: 127.0.0.1, port: 0}}
storage: {enabled: true, driver: local, local: {root_path: uploads, multipart_storage: file}}
message_queue: {enabled: false}
redis: {enabled: false}
`)
	app, err := assemble(t.Context(), cfg, serviceEntries(cfg), nil)
	require.NoError(t, err)
	defer func() { require.NoError(t, app.CloseResources(t.Context())) }()
	require.Nil(t, app.HTTPServer)
	require.Nil(t, app.MessageQueue)
	require.Nil(t, app.RedisMain)
	require.Nil(t, app.RedisCache)
	row := fileEntity.File{Name: "report.pdf", Path: "reports/report.pdf", MediaType: 4}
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

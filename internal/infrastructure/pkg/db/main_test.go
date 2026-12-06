package db

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormLogger "gorm.io/gorm/logger"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/logger"
)

func TestPostgresDSNRoundTrip(t *testing.T) {
	cfg := config.DatabaseConfig{
		Host:     "/var/run/a socket",
		Port:     15433,
		Username: "a user'@example.com",
		Password: ` pass'\?&:/@# `,
	}
	for _, name := range []string{"", `/a db'\&?#`} {
		cfg.Database = name
		parsed, err := pgx.ParseConfig(postgresDSN(cfg))
		require.NoError(t, err)
		require.Equal(t, cfg.Host, parsed.Host)
		require.Equal(t, uint16(cfg.Port), parsed.Port)
		require.Equal(t, name, parsed.Database)
		require.Equal(t, cfg.Username, parsed.User)
		require.Equal(t, cfg.Password, parsed.Password)
		require.Equal(t, "Asia/Shanghai", parsed.RuntimeParams["TimeZone"])
	}
}

func TestCanceledPingClosesPool(t *testing.T) {
	t.Chdir(t.TempDir())
	closeLog, err := logger.InitLogger(&config.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, closeLog()) })
	pool, err := sql.Open("pgx", "host=127.0.0.1 port=1")
	require.NoError(t, err)
	defer func() { require.NoError(t, pool.Close()) }()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = openDatabase(
		ctx,
		postgres.New(postgres.Config{Conn: pool}),
		&config.Config{},
	)
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(
		t,
		pool.PingContext(t.Context()),
		"database is closed",
	)
}

func TestMySQLInitializationHonorsCancellation(t *testing.T) {
	t.Chdir(t.TempDir())
	closeLog, err := logger.InitLogger(&config.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, closeLog()) })
	socket, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer func() { require.NoError(t, socket.Close()) }()
	cfg := &config.Config{}
	cfg.Database.Driver = "mysql"
	cfg.Database.Host = "127.0.0.1"
	cfg.Database.Port = socket.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Initialize(ctx, cfg)
		done <- err
	}()
	require.NoError(t, socket.SetDeadline(time.Now().Add(2*time.Second)))
	conn, err := socket.Accept()
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(2 * time.Second):
		t.Fatal("MySQL startup blocked on the server greeting after cancellation")
	}
}

func TestConfiguredPoolReusesConnection(t *testing.T) {
	dsn := os.Getenv("APP_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires APP_TEST_POSTGRES_DSN")
	}
	t.Chdir(t.TempDir())
	closeLog, err := logger.InitLogger(&config.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, closeLog()) })
	cfg := config.DatabaseConfig{
		MaxOpenConns:    4,
		MaxIdleConns:    2,
		ConnMaxLifetime: time.Minute,
	}
	db, err := openDatabase(t.Context(), postgres.Open(dsn), &config.Config{Database: cfg})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	require.Equal(t, 4, pool.Stats().MaxOpenConnections)
	var first, second int
	require.NoError(t, pool.QueryRowContext(t.Context(), "SELECT pg_backend_pid()").Scan(&first))
	require.NoError(t, pool.QueryRowContext(t.Context(), "SELECT pg_backend_pid()").Scan(&second))
	require.Equal(t, first, second)
	require.Equal(t, 1, pool.Stats().Idle)
}

func TestGormSQLSpansRespectConfigAndRedactValues(t *testing.T) {
	t.Chdir(t.TempDir())
	closeLog, err := logger.InitLogger(&config.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, closeLog()) })
	rec := tracetest.NewSpanRecorder()
	prev := otel.GetTracerProvider()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(prev)
		require.NoError(t, provider.Shutdown(context.Background()))
	})
	ctx, parent := provider.Tracer("test").Start(t.Context(), "request")
	defer parent.End()

	for _, tc := range []struct{ monitor, tracing bool }{
		{true, false},
		{false, true},
		{true, true},
	} {
		cfg := &config.Config{}
		cfg.Database.TracerEnable = tc.tracing
		cfg.Monitor.Enabled = &tc.monitor
		db, err := gorm.Open(postgres.Open(""), &gorm.Config{
			DisableAutomaticPing: true,
			DryRun:               true,
			Logger:               NewGormLogger(cfg),
		})
		require.NoError(t, err)
		pool, err := db.DB()
		require.NoError(t, err)
		require.NoError(t, db.WithContext(ctx).Exec("SELECT ?", "private-value").Error)
		require.NoError(t, pool.Close())
		spans := rec.Ended()
		if !tc.monitor || !tc.tracing {
			require.Empty(t, spans)
			continue
		}
		require.Len(t, spans, 1)
		span := spans[0]
		require.Equal(t, "gorm.sql", span.Name())
		require.Equal(t, trace.SpanKindClient, span.SpanKind())
		require.Equal(t, parent.SpanContext(), span.Parent())
		require.Empty(t, span.Attributes())
		require.Empty(t, span.Events())
	}
}

func TestSQLSpanLogsHideSensitiveText(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	rec := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	t.Cleanup(func() { require.NoError(t, provider.Shutdown(context.Background())) })
	l := &GormLogger{
		SlowThreshold: time.Second,
		_zapLogger:    zap.New(core),
		tracer:        provider.Tracer("test"),
	}
	query := func() (string, int64) { return "SELECT 'private-value'", 3 }
	log := l.LogMode(gormLogger.Warn)
	log.Trace(t.Context(), time.Now().Add(-2*time.Second), query, nil)
	log.Trace(t.Context(), time.Now(), query, errors.New("private-driver-error"))
	entries := logs.All()
	require.Len(t, entries, 2)
	require.Equal(t, "SQL SLOW: gorm.sql", entries[0].Message)
	require.Equal(t, "SQL ERROR: gorm.sql", entries[1].Message)
	for _, entry := range entries {
		fields := entry.ContextMap()
		require.NotContains(t, fields, "error")
		require.NotEmpty(t, fields["trace_id"])
		require.EqualValues(t, 3, fields["rows"])
	}
	spans := rec.Ended()
	require.Len(t, spans, 2)
	require.Empty(t, spans[1].Status().Description)
	require.Empty(t, spans[1].Events())
}

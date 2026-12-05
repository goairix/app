package db

import (
	"context"
	"database/sql"
	"net"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/logger"
)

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
		config.DatabaseConfig{},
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
	db, err := openDatabase(t.Context(), postgres.Open(dsn), cfg)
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

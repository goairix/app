package db

import (
	"context"
	"database/sql"
	"net"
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
	_, err = openDatabase(ctx, postgres.New(postgres.Config{Conn: pool}))
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(t, pool.PingContext(t.Context()), "database is closed")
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
	cfg.Database.Driver, cfg.Database.Host, cfg.Database.Port = "mysql", "127.0.0.1", socket.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := Initialize(ctx, cfg); done <- err }()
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

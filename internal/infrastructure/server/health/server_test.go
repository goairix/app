package health

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/goairix/app/internal/infrastructure/config"
)

func TestHealthServerStartServeAndStop(t *testing.T) {
	cfg := &config.Config{}
	cfg.Server.Health.Enabled = true
	cfg.Server.Health.Port = 0

	s := NewServer(cfg)
	require.NoError(t, s.Start())

	s.mu.Lock()
	addr := s.listener.Addr().String()
	s.mu.Unlock()

	conn, err := net.DialTimeout("tcp4", addr, time.Second)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Second)))
	body, err := io.ReadAll(conn)
	require.NoError(t, err)
	require.Equal(t, "running", string(body))

	require.NoError(t, s.Stop(t.Context()))
	// 重复 Stop 不应报错或 panic。
	require.NoError(t, s.Stop(t.Context()))
}

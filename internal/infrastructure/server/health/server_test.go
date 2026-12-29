package health

import (
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/lifecycle"
)

func TestHealthServerStartServeAndStop(t *testing.T) {
	cfg := &config.Config{}
	cfg.Server.Health.Enabled = true
	cfg.Server.Health.Port = 0

	var drained atomic.Bool
	s := NewServer(cfg)
	s.Probe().SetOnDrain(func() {
		drained.Store(true)
		s.Probe().CompareAndSwapState(lifecycle.StateReady, lifecycle.StateDraining)
	})
	require.NoError(t, s.Start())

	baseURL := "http://" + s.Addr()
	client := &http.Client{Timeout: time.Second}

	check := func(method, path string, want int) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, baseURL+path, nil)
		require.NoError(t, err)
		resp, err := client.Do(req)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, want, resp.StatusCode, "%s %s", method, path)
	}

	// 启动初期处于 Starting 状态：livez=200，startupz/readyz/health/healthz=503。
	check(http.MethodGet, "/livez", http.StatusOK)
	check(http.MethodGet, "/startupz", http.StatusServiceUnavailable)
	check(http.MethodGet, "/readyz", http.StatusServiceUnavailable)
	check(http.MethodGet, "/health", http.StatusServiceUnavailable)
	check(http.MethodGet, "/healthz", http.StatusServiceUnavailable)

	// MarkReady 后全绿。
	s.MarkReady()
	require.Equal(t, lifecycle.StateReady, s.State())
	check(http.MethodGet, "/startupz", http.StatusOK)
	check(http.MethodGet, "/readyz", http.StatusOK)
	check(http.MethodGet, "/health", http.StatusOK)
	check(http.MethodGet, "/healthz", http.StatusOK)

	// loopback POST /-/drain 触发摘流，/readyz 立即返回 503。
	check(http.MethodPost, "/-/drain", http.StatusOK)
	require.True(t, drained.Load())
	check(http.MethodGet, "/readyz", http.StatusServiceUnavailable)
	check(http.MethodGet, "/livez", http.StatusOK)

	require.NoError(t, s.Stop(t.Context()))
	// 重复 Stop 不应报错或 panic。
	require.NoError(t, s.Stop(t.Context()))
}

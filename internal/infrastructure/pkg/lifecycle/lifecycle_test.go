package lifecycle

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestProbeServerLifecycleAndDrainEndpoint(t *testing.T) {
	mgr := NewManager(Options{
		ProbeAddr:            "127.0.0.1:0",
		DrainPropagationWait: 50 * time.Millisecond,
		IngressDrainTimeout:  time.Second,
		CleanupTimeout:       time.Second,
	})
	if err := mgr.StartProbe(); err != nil {
		t.Fatalf("StartProbe failed: %v", err)
	}
	defer func() { _ = mgr.Shutdown() }()

	baseURL := "http://" + mgr.Probe().Addr()
	client := &http.Client{Timeout: 2 * time.Second}

	assertStatus := func(method, path string, want int) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, baseURL+path, nil)
		if err != nil {
			t.Fatalf("new request %s %s: %v", method, path, err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("do %s %s: %v", method, path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s %s status = %d, want %d", method, path, resp.StatusCode, want)
		}
	}

	// Starting 阶段：startupz=503, readyz=503, health=503, healthz=503, livez=200
	assertStatus(http.MethodGet, "/startupz", http.StatusServiceUnavailable)
	assertStatus(http.MethodGet, "/readyz", http.StatusServiceUnavailable)
	assertStatus(http.MethodGet, "/health", http.StatusServiceUnavailable)
	assertStatus(http.MethodGet, "/healthz", http.StatusServiceUnavailable)
	assertStatus(http.MethodGet, "/livez", http.StatusOK)

	// MarkReady 后全绿
	mgr.MarkReady()
	assertStatus(http.MethodGet, "/startupz", http.StatusOK)
	assertStatus(http.MethodGet, "/readyz", http.StatusOK)
	assertStatus(http.MethodGet, "/health", http.StatusOK)
	assertStatus(http.MethodGet, "/healthz", http.StatusOK)
	assertStatus(http.MethodGet, "/livez", http.StatusOK)

	// /-/drain 拒绝 GET，接受 loopback POST
	assertStatus(http.MethodGet, "/-/drain", http.StatusMethodNotAllowed)

	deregistered := make(chan struct{}, 1)
	mgr.OnDeregister("test-deregister", func(context.Context) error {
		deregistered <- struct{}{}
		return nil
	})
	assertStatus(http.MethodPost, "/-/drain", http.StatusOK)

	select {
	case <-deregistered:
	case <-time.After(time.Second):
		t.Fatal("expected deregister hook to run on /-/drain")
	}

	// Draining 阶段：readyz/health/healthz 立即返回 503，startupz/livez 仍返回 200
	assertStatus(http.MethodGet, "/readyz", http.StatusServiceUnavailable)
	assertStatus(http.MethodGet, "/health", http.StatusServiceUnavailable)
	assertStatus(http.MethodGet, "/healthz", http.StatusServiceUnavailable)
	assertStatus(http.MethodGet, "/startupz", http.StatusOK)
	assertStatus(http.MethodGet, "/livez", http.StatusOK)
}

func TestManagerShutdownOrderAndPropagationDeduplication(t *testing.T) {
	mgr := NewManager(Options{
		DisableProbe:          true,
		DrainPropagationWait:  120 * time.Millisecond,
		IngressDrainTimeout:   time.Second,
		BackgroundWaitTimeout: time.Second,
		CleanupTimeout:        time.Second,
	})

	var (
		mu     sync.Mutex
		events []string
	)
	record := func(e string) {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
	}

	bgExited := make(chan struct{})
	mgr.Go("bg-worker", func(ctx context.Context) {
		<-ctx.Done()
		record("bg-exit")
		close(bgExited)
	})

	mgr.OnDeregister("deregister", func(context.Context) error {
		record("deregister")
		return nil
	})
	mgr.OnDrain("drain", func(context.Context) error {
		record("drain")
		return nil
	})
	mgr.OnFlush("flush-1", func(context.Context) error {
		record("flush-1")
		return nil
	})
	mgr.OnFlush("flush-2", func(context.Context) error {
		record("flush-2")
		return nil
	})
	mgr.OnCleanup("cleanup-db", func(context.Context) error {
		record("cleanup-db")
		return nil
	})

	// 模拟 preStop 提前 70ms 触发 BeginDrain
	mgr.BeginDrain()
	time.Sleep(70 * time.Millisecond)

	start := time.Now()
	if err := mgr.Shutdown(); err != nil {
		t.Fatalf("Shutdown returned unexpected error: %v", err)
	}
	elapsed := time.Since(start)

	// 应仅补足剩余 ~50ms，而不是完整再睡 120ms
	if elapsed < 30*time.Millisecond || elapsed > 110*time.Millisecond {
		t.Fatalf("unexpected shutdown propagation wait: %v (expected ~50ms)", elapsed)
	}

	<-bgExited
	want := []string{"deregister", "drain", "bg-exit", "flush-1", "flush-2", "cleanup-db"}
	if !slices.Equal(events, want) {
		t.Fatalf("shutdown order = %v, want %v", events, want)
	}
	if mgr.State() != StateStopped {
		t.Fatalf("final state = %v, want stopped", mgr.State())
	}
}

func TestManagerSkipsPropagationWaitWhenNeverReady(t *testing.T) {
	mgr := NewManager(Options{
		DisableProbe:          true,
		DrainPropagationWait:  2 * time.Second,
		IngressDrainTimeout:   time.Second,
		BackgroundWaitTimeout: time.Second,
		CleanupTimeout:        time.Second,
	})

	var deregCalled atomic.Int32
	mgr.OnDeregister("publications-withdraw", func(context.Context) error {
		deregCalled.Add(1)
		return nil
	})

	start := time.Now()
	if err := mgr.Shutdown(); err != nil {
		t.Fatalf("Shutdown returned error: %v", err)
	}
	if deregCalled.Load() != 1 {
		t.Fatalf("deregister calls = %d, want 1", deregCalled.Load())
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("expected immediate rollback shutdown before MarkReady, took %v", elapsed)
	}
}

func TestManagerShutdownReservesCleanupBudgetWhenDrainTimesOut(t *testing.T) {
	mgr := NewManager(Options{
		DisableProbe:          true,
		DrainPropagationWait:  -1,
		IngressDrainTimeout:   2 * time.Second,
		BackgroundWaitTimeout: 50 * time.Millisecond,
		CleanupTimeout:        200 * time.Millisecond,
	})
	mgr.MarkReady()

	mgr.OnDrain("stalled-http", func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	var flushAlive, cleanupAlive atomic.Bool
	mgr.OnFlush("otel-flush", func(ctx context.Context) error {
		flushAlive.Store(ctx.Err() == nil)
		return nil
	})
	mgr.OnCleanup("db-close", func(ctx context.Context) error {
		cleanupAlive.Store(ctx.Err() == nil)
		return nil
	})

	total, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	err := mgr.ShutdownWithContext(total)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected drain deadline exceeded error, got %v", err)
	}
	if !flushAlive.Load() || !cleanupAlive.Load() {
		t.Fatalf("Phase 4 starved by Phase 3 timeout: flushAlive=%v cleanupAlive=%v", flushAlive.Load(), cleanupAlive.Load())
	}
}

func TestResolveAdvertiseIP(t *testing.T) {
	t.Setenv("ADVERTISE_IP", "10.20.30.40")
	t.Setenv("POD_IP", "10.0.0.2")
	if got := ResolveAdvertiseIP(); got != "10.20.30.40" {
		t.Fatalf("ADVERTISE_IP priority failed: got %q", got)
	}
	if got := ResolveEnvAdvertiseIP(); got != "10.20.30.40" {
		t.Fatalf("ResolveEnvAdvertiseIP failed: got %q", got)
	}

	t.Setenv("ADVERTISE_IP", "")
	if got := ResolveAdvertiseIP(); got != "10.0.0.2" {
		t.Fatalf("POD_IP priority failed: got %q", got)
	}

	t.Setenv("SERVICE_VERSION", "v2.3.4")
	if got := ResolveServiceVersion("v1.0.0"); got != "v2.3.4" {
		t.Fatalf("ResolveServiceVersion failed: got %q", got)
	}

	// 非法/不可路由地址应被过滤，不直接透传注册
	for _, bad := range []string{"0.0.0.0", "127.0.0.1", "169.254.1.2", "224.0.0.1", "::1", "::"} {
		t.Setenv("ADVERTISE_IP", bad)
		t.Setenv("POD_IP", "10.99.88.77")
		if got := ResolveAdvertiseIP(); got != "10.99.88.77" {
			t.Fatalf("expected invalid ADVERTISE_IP %q to be skipped, got %q", bad, got)
		}
	}
}

func TestProbeServerSecurityAndMethodValidation(t *testing.T) {
	secretErr := errors.New("postgres://admin:supersecret@10.0.0.5:5432/db connection refused")
	mgr := NewManager(Options{
		ProbeAddr:            "127.0.0.1:0",
		DrainPropagationWait: 10 * time.Millisecond,
	}, func(context.Context) error {
		return secretErr
	})
	if err := mgr.StartProbe(); err != nil {
		t.Fatalf("StartProbe failed: %v", err)
	}
	// 重复调用 StartProbe 应幂等，不报错不泄漏
	if err := mgr.StartProbe(); err != nil {
		t.Fatalf("second StartProbe failed: %v", err)
	}
	defer func() { _ = mgr.Shutdown() }()
	mgr.MarkReady()

	baseURL := "http://" + mgr.Probe().Addr()
	client := &http.Client{Timeout: 2 * time.Second}

	// POST /readyz 应返回 405
	postReq, err := http.NewRequestWithContext(t.Context(), http.MethodPost, baseURL+"/readyz", nil)
	if err != nil {
		t.Fatalf("new POST /readyz failed: %v", err)
	}
	resp, err := client.Do(postReq)
	if err != nil {
		t.Fatalf("POST /readyz failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /readyz status = %d, want 405", resp.StatusCode)
	}

	// HEAD /livez 应返回 200 + Cache-Control: no-store + 空响应体
	req, err := http.NewRequestWithContext(t.Context(), http.MethodHead, baseURL+"/livez", nil)
	if err != nil {
		t.Fatalf("new HEAD /livez failed: %v", err)
	}
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("HEAD /livez failed: %v", err)
	}
	headBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(headBody) != 0 {
		t.Fatalf("HEAD /livez status=%d bodyLen=%d, want 200 empty", resp.StatusCode, len(headBody))
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}

	// /readyz checker 失败时不应泄漏底层敏感错误信息
	getReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, baseURL+"/readyz", nil)
	if err != nil {
		t.Fatalf("new GET /readyz failed: %v", err)
	}
	resp, err = client.Do(getReq)
	if err != nil {
		t.Fatalf("GET /readyz failed: %v", err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("GET /readyz status = %d, want 503", resp.StatusCode)
	}
	if strings.Contains(string(bodyBytes), "supersecret") || strings.Contains(string(bodyBytes), "10.0.0.5") {
		t.Fatalf("readiness response leaked internal error details: %s", string(bodyBytes))
	}

	// 非 loopback 地址调用 POST /-/drain 应返回 403
	rec := httptest.NewRecorder()
	drainReq := httptest.NewRequest(http.MethodPost, "/-/drain", nil)
	drainReq.RemoteAddr = "10.244.1.15:54321"
	mgr.Probe().handleDrain(rec, drainReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-loopback /-/drain status = %d, want 403", rec.Code)
	}
}

func TestManagerEarlyDrainLateHookAndPostShutdownGoSafety(t *testing.T) {
	mgr := NewManager(Options{
		DisableProbe:          true,
		DrainPropagationWait:  20 * time.Millisecond,
		IngressDrainTimeout:   time.Second,
		BackgroundWaitTimeout: time.Second,
		CleanupTimeout:        time.Second,
	})

	// 模拟 preStop 在 MarkReady 和 OnDeregister 之前提前到达
	mgr.BeginDrain()
	mgr.MarkReady()
	if mgr.State() != StateDraining {
		t.Fatalf("MarkReady must not overwrite StateDraining, got %v", mgr.State())
	}

	var lateDeregisterCalls atomic.Int32
	mgr.OnDeregister("late-hook", func(context.Context) error {
		lateDeregisterCalls.Add(1)
		return nil
	})

	if err := mgr.Shutdown(); err != nil {
		t.Fatalf("Shutdown returned error: %v", err)
	}
	if lateDeregisterCalls.Load() != 1 {
		t.Fatalf("late OnDeregister calls = %d, want 1", lateDeregisterCalls.Load())
	}

	// Shutdown 之后再调用 Go 不得 panic
	mgr.Go("after-shutdown", func(context.Context) {})
}

// --- PG Advisory Lock 回归测试（验证独立 sql.Conn 加解锁且不污染 gorm.DB Statement.Table） ---

type fakePGDriver struct {
	mu      sync.Mutex
	queries []string
}

func (d *fakePGDriver) Open(string) (driver.Conn, error) {
	return &fakePGConn{drv: d}, nil
}

type fakePGConn struct {
	drv *fakePGDriver
}

func (c *fakePGConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not implemented") }
func (c *fakePGConn) Close() error                        { return nil }
func (c *fakePGConn) Begin() (driver.Tx, error)           { return nil, errors.New("not implemented") }

func (c *fakePGConn) ExecContext(
	_ context.Context,
	query string,
	_ []driver.NamedValue,
) (driver.Result, error) {
	c.drv.mu.Lock()
	c.drv.queries = append(c.drv.queries, query)
	c.drv.mu.Unlock()
	return driver.RowsAffected(0), nil
}

func TestWithPGAdvisoryLockAcquiresAndReleasesOnDedicatedConn(t *testing.T) {
	drv := &fakePGDriver{}
	sql.Register("fake_pg_lifecycle_test", drv)
	sqlDB, err := sql.Open("fake_pg_lifecycle_test", "")
	if err != nil {
		t.Fatalf("sql.Open failed: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	var ran bool
	err = WithPGAdvisoryLock(t.Context(), sqlDB, "goairix-app", func() error {
		ran = true
		return nil
	})
	if err != nil {
		t.Fatalf("WithPGAdvisoryLock failed: %v", err)
	}
	if !ran {
		t.Fatal("expected callback to run under advisory lock")
	}

	want := []string{
		"SELECT pg_advisory_lock($1)",
		"SELECT pg_advisory_unlock($1)",
	}
	if !slices.Equal(drv.queries, want) {
		t.Fatalf("queries = %v, want %v", drv.queries, want)
	}
}

package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Hook 生命周期关停阶段回调。
type Hook struct {
	Name string
	Fn   func(ctx context.Context) error
}

// Options 生命周期编排器配置。
type Options struct {
	// Probe 可选的外部探针服务实例（例如由 DI 构造的 health.Server 内部探针）；为空时按 ProbeAddr 自动创建。
	Probe *ProbeServer
	// ProbeAddr 探针 HTTP 服务监听地址，默认 ":5000"（仅在 Probe 为 nil 时生效）。
	ProbeAddr string
	// DisableProbe 为 true 时不启动也不关闭探针端口（适用于测试或禁用健康检查端口场景）。
	DisableProbe bool
	// DeregisterTimeout Phase 1 摘流钩子超时上限，默认 5s。
	DeregisterTimeout time.Duration
	// DrainPropagationWait Phase 2 摘流后等待路由/Endpoints 传播的静默期；
	// 0 表示使用默认 6s，负值表示禁用等待（0s）。
	DrainPropagationWait time.Duration
	// IngressDrainTimeout Phase 3 HTTP/gRPC/流式任务并发排空的总超时上限，默认 30s。
	IngressDrainTimeout time.Duration
	// BackgroundWaitTimeout Phase 3.5 取消根 ctx 后等待托管后台协程退出的上限，默认 5s。
	BackgroundWaitTimeout time.Duration
	// CleanupTimeout Phase 4 Flush 与底层连接池释放超时上限，默认 10s。
	CleanupTimeout time.Duration
}

// Manager 统一编排服务的探针状态机、后台协程与四阶段优雅关机流程：
//   - Phase 1 (BeginDrain): 切 Draining (/readyz=503) + 并发执行 OnDeregister 钩子
//   - Phase 2: 补足剩余的 DrainPropagationWait 路由传播静默期（避免 preStop 与 SIGTERM 重复等待）
//   - Phase 3: 切 Stopping + 并发执行 OnDrain 钩子排空在途请求/流式任务
//   - Phase 3.5: 取消根 Context 并等待托管后台协程退出
//   - Phase 4: 串行执行 OnFlush -> OnCleanup -> 关闭探针端口 -> 切 Stopped
type Manager struct {
	opts  Options
	probe *ProbeServer

	parentCtx  context.Context
	rootCtx    context.Context
	rootCancel context.CancelFunc

	mu               sync.Mutex
	onDeregister     []Hook
	deregisterRanIdx int // 已执行到的 onDeregister 下标，防止 preStop 先于钩子注册时漏摘流
	onDrain          []Hook
	onFlush          []Hook
	onCleanup        []Hook

	bgMu     sync.Mutex
	bgClosed bool
	bgWG     sync.WaitGroup

	drainMu       sync.Mutex // 串行化 BeginDrain 调用，保证已注册摘流钩子不重复执行且无并发竞态
	drainedAt     time.Time
	deregisterErr error
	explicitDrain atomic.Bool
	wasReady      atomic.Bool

	shutdownOnce sync.Once
	shutdownErr  error
}

// NewManager 创建生命周期编排器。
func NewManager(opts Options, checkers ...ReadinessChecker) *Manager {
	return NewManagerWithContext(context.Background(), opts, checkers...)
}

// NewManagerWithContext 基于父上下文创建生命周期编排器。
// 父上下文取消不会绕过四阶段关停，调用方可通过 WaitAndShutdown 或 ShutdownWithContext 执行收尾。
func NewManagerWithContext(parent context.Context, opts Options, checkers ...ReadinessChecker) *Manager {
	if parent == nil {
		parent = context.Background()
	}
	if opts.ProbeAddr == "" {
		opts.ProbeAddr = ":5000"
	}
	if opts.DeregisterTimeout <= 0 {
		opts.DeregisterTimeout = 5 * time.Second
	}
	if opts.DrainPropagationWait < 0 {
		opts.DrainPropagationWait = 0
	} else if opts.DrainPropagationWait == 0 {
		opts.DrainPropagationWait = 6 * time.Second
	}
	if opts.IngressDrainTimeout <= 0 {
		opts.IngressDrainTimeout = 30 * time.Second
	}
	if opts.BackgroundWaitTimeout <= 0 {
		opts.BackgroundWaitTimeout = 5 * time.Second
	}
	if opts.CleanupTimeout <= 0 {
		opts.CleanupTimeout = 10 * time.Second
	}

	ctx, cancel := context.WithCancel(context.WithoutCancel(parent))
	m := &Manager{
		opts:       opts,
		parentCtx:  parent,
		rootCtx:    ctx,
		rootCancel: cancel,
	}
	if opts.Probe != nil {
		m.probe = opts.Probe
		m.probe.SetOnDrain(m.BeginDrain)
	} else {
		m.probe = NewProbeServer(opts.ProbeAddr, m.BeginDrain, checkers...)
	}
	return m
}

// Context 返回可取消的应用根 Context，所有后台巡检/定时协程应监听此 Context。
func (m *Manager) Context() context.Context {
	return m.rootCtx
}

// Probe 返回内部探针服务实例。
func (m *Manager) Probe() *ProbeServer {
	return m.probe
}

// State 返回当前生命周期状态。
func (m *Manager) State() State {
	return m.probe.State()
}

// Go 托管启动后台协程，内建 panic 恢复，停机时自动通过根 Context 通知退出并等待收敛。
// 若管理器已进入后台协程收尾阶段，将拒绝启动新协程并记录告警，杜绝 WaitGroup 并发 Add/Wait panic。
func (m *Manager) Go(name string, fn func(ctx context.Context)) {
	if fn == nil {
		return
	}
	m.bgMu.Lock()
	if m.bgClosed {
		m.bgMu.Unlock()
		slog.Warn("lifecycle: ignoring Go() after shutdown background drain started", "name", name)
		return
	}
	m.bgWG.Add(1)
	m.bgMu.Unlock()

	go func() {
		defer m.bgWG.Done()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("lifecycle: background goroutine panicked",
					"name", name,
					"panic", r,
					"stack", string(debug.Stack()),
				)
			}
		}()
		fn(m.rootCtx)
	}()
}

// StartProbe 启动探针端口（初始状态为 StateStarting）。
func (m *Manager) StartProbe() error {
	if m.opts.DisableProbe {
		return nil
	}
	return m.probe.Start()
}

// MarkReady 原子标记服务就绪（仅当处于 StateStarting 时切换，避免覆盖已进入的 Draining 状态）。
func (m *Manager) MarkReady() {
	if m.probe.CompareAndSwapState(StateStarting, StateReady) {
		m.wasReady.Store(true)
	}
}

// OnDeregister 注册 Phase 1 摘流钩子（并发执行）：如网关/gRPC etcd 摘流、停 MQ 拉取、停 Cron。
func (m *Manager) OnDeregister(name string, fn func(ctx context.Context) error) {
	if fn == nil {
		return
	}
	m.mu.Lock()
	m.onDeregister = append(m.onDeregister, Hook{Name: name, Fn: fn})
	m.mu.Unlock()
}

// OnDrain 注册 Phase 3 排空钩子（并发执行）：如 HTTP Shutdown、gRPC Shutdown、流式执行排空。
func (m *Manager) OnDrain(name string, fn func(ctx context.Context) error) {
	if fn == nil {
		return
	}
	m.mu.Lock()
	m.onDrain = append(m.onDrain, Hook{Name: name, Fn: fn})
	m.mu.Unlock()
}

// OnFlush 注册 Phase 4a 遥测/事件刷盘钩子（按注册顺序串行执行）。
func (m *Manager) OnFlush(name string, fn func(ctx context.Context) error) {
	if fn == nil {
		return
	}
	m.mu.Lock()
	m.onFlush = append(m.onFlush, Hook{Name: name, Fn: fn})
	m.mu.Unlock()
}

// OnCleanup 注册 Phase 4b 底层资源关闭钩子（按注册顺序串行执行）：如 DB/Redis/MQ 连接释放。
func (m *Manager) OnCleanup(name string, fn func(ctx context.Context) error) {
	if fn == nil {
		return
	}
	m.mu.Lock()
	m.onCleanup = append(m.onCleanup, Hook{Name: name, Fn: fn})
	m.mu.Unlock()
}

// BeginDrain 幂等触发 Phase 1：状态单调切为 Draining，并发执行尚未执行的摘流钩子并记录完成时间。
// 若 preStop 极早触发时部分 OnDeregister 尚未注册，后续 Shutdown 再次调用 BeginDrain 时会补执行剩余钩子并刷新计时。
func (m *Manager) BeginDrain() {
	m.explicitDrain.Store(true)
	m.beginDrain(context.Background())
}

func (m *Manager) beginDrain(parent context.Context) {
	m.drainMu.Lock()
	defer m.drainMu.Unlock()

	// 仅允许单调推进 Starting/Ready -> Draining，绝不从 Stopping/Stopped 回退。
	enteredDraining := m.probe.CompareAndSwapState(StateStarting, StateDraining) ||
		m.probe.CompareAndSwapState(StateReady, StateDraining)
	if enteredDraining {
		slog.Info("lifecycle: entering draining state")
	}

	m.mu.Lock()
	var pending []Hook
	if m.deregisterRanIdx < len(m.onDeregister) {
		pending = append([]Hook(nil), m.onDeregister[m.deregisterRanIdx:]...)
		m.deregisterRanIdx = len(m.onDeregister)
	}
	m.mu.Unlock()

	if len(pending) > 0 {
		ctx, cancel := context.WithTimeout(parent, m.opts.DeregisterTimeout)
		err := runHooksParallel(ctx, "deregister", pending)
		cancel()
		m.deregisterErr = errors.Join(m.deregisterErr, err)
		m.drainedAt = time.Now()
		return
	}

	if enteredDraining || m.drainedAt.IsZero() {
		m.drainedAt = time.Now()
	}
}

// Shutdown 幂等执行完整的四阶段优雅关机流程。
func (m *Manager) Shutdown() error {
	return m.ShutdownWithContext(context.Background())
}

// ShutdownWithContext 幂等执行完整的四阶段优雅关机流程，并在总截止时间到达时协同收敛各阶段。
func (m *Manager) ShutdownWithContext(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	m.shutdownOnce.Do(func() {
		var errs []error

		// Phase 1: 立即摘流（若 preStop 已提前执行全部钩子则跳过；若有晚注册钩子则自动补执行）。
		m.beginDrain(ctx)
		m.drainMu.Lock()
		elapsed := time.Since(m.drainedAt)
		if m.deregisterErr != nil {
			errs = append(errs, m.deregisterErr)
		}
		m.drainMu.Unlock()

		// Phase 2: 仅当服务曾就绪或外部主动触发过摘流时，补足剩余的路由传播静默期（避免与 preStop 重复睡眠；
		// 启动中途失败回滚时直接跳过等待）。
		if (m.wasReady.Load() || m.explicitDrain.Load()) && m.opts.DrainPropagationWait > 0 {
			if remain := m.opts.DrainPropagationWait - elapsed; remain > 0 {
				slog.Info("lifecycle: waiting for routing propagation", "wait", remain.String())
				timer := time.NewTimer(remain)
				select {
				case <-timer.C:
				case <-ctx.Done():
					timer.Stop()
				}
			}
		}

		// Phase 3: 并发排空在途流量；当总 ctx 带截止时间时，为 Phase 4 预留尾部清理与遥测刷盘预算。
		m.probe.SetState(StateStopping)
		m.mu.Lock()
		drainHooks := append([]Hook(nil), m.onDrain...)
		flushHooks := append([]Hook(nil), m.onFlush...)
		cleanupHooks := append([]Hook(nil), m.onCleanup...)
		m.mu.Unlock()

		drainBudget := m.opts.IngressDrainTimeout
		if deadline, hasDeadline := ctx.Deadline(); hasDeadline {
			remaining := max(0, time.Until(deadline))
			reserve := min(m.opts.CleanupTimeout, remaining/4)
			if maxDrain := max(0, remaining-reserve); drainBudget > maxDrain {
				drainBudget = maxDrain
			}
		}
		drainCtx, drainCancel := context.WithTimeout(ctx, drainBudget)
		if err := runHooksParallel(drainCtx, "drain", drainHooks); err != nil {
			errs = append(errs, err)
		}
		drainCancel()

		// Phase 3.5: 封锁新后台协程注册、取消根 Context 并等待已托管后台协程收敛。
		m.bgMu.Lock()
		m.bgClosed = true
		m.bgMu.Unlock()
		m.rootCancel()
		if !waitGroupWithTimeout(ctx, &m.bgWG, m.opts.BackgroundWaitTimeout) {
			slog.Warn("lifecycle: background goroutines did not exit within timeout",
				"timeout", m.opts.BackgroundWaitTimeout.String(),
			)
		}

		// Phase 4: Flush 与释放底层连接池（串行执行保证依赖顺序）。
		cleanCtx, cleanCancel := context.WithTimeout(ctx, m.opts.CleanupTimeout)
		if err := runHooksSequential(cleanCtx, "flush", flushHooks); err != nil {
			errs = append(errs, err)
		}
		if err := runHooksSequential(cleanCtx, "cleanup", cleanupHooks); err != nil {
			errs = append(errs, err)
		}
		if !m.opts.DisableProbe {
			if err := m.probe.Shutdown(cleanCtx); err != nil {
				slog.Warn("lifecycle: probe server shutdown failed", "error", err)
				errs = append(errs, fmt.Errorf("probe shutdown: %w", err))
			}
		}
		cleanCancel()

		m.probe.SetState(StateStopped)
		slog.Info("lifecycle: graceful shutdown completed")
		m.shutdownErr = errors.Join(errs...)
	})
	return m.shutdownErr
}

// WaitAndShutdown 阻塞监听 SIGINT/SIGTERM 信号或父上下文取消，收到后执行优雅关机。
func (m *Manager) WaitAndShutdown() error {
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	select {
	case sig := <-sigCh:
		slog.Info("lifecycle: signal received, starting graceful shutdown", "signal", sig.String())
	case <-m.parentCtx.Done():
		slog.Info("lifecycle: context canceled, starting graceful shutdown")
	}
	return m.Shutdown()
}

func runHooksParallel(ctx context.Context, phase string, hooks []Hook) error {
	if len(hooks) == 0 {
		return nil
	}
	errs := make([]error, len(hooks))
	var wg sync.WaitGroup
	for i, h := range hooks {
		wg.Go(func() {
			errs[i] = execHook(ctx, phase, h)
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

func runHooksSequential(ctx context.Context, phase string, hooks []Hook) error {
	var errs []error
	for _, h := range hooks {
		if err := execHook(ctx, phase, h); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func execHook(ctx context.Context, phase string, hook Hook) (retErr error) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("lifecycle: hook panicked",
				"phase", phase,
				"hook", hook.Name,
				"panic", r,
				"stack", string(debug.Stack()),
			)
			retErr = fmt.Errorf("lifecycle %s hook %q panicked: %v", phase, hook.Name, r)
		}
	}()
	start := time.Now()
	if err := hook.Fn(ctx); err != nil {
		slog.Warn("lifecycle: hook returned error",
			"phase", phase,
			"hook", hook.Name,
			"duration", time.Since(start).String(),
			"error", err,
		)
		return fmt.Errorf("%s %s: %w", phase, hook.Name, err)
	}
	slog.Info("lifecycle: hook completed",
		"phase", phase,
		"hook", hook.Name,
		"duration", time.Since(start).String(),
	)
	return nil
}

func waitGroupWithTimeout(ctx context.Context, wg *sync.WaitGroup, timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	case <-ctx.Done():
		return false
	}
}

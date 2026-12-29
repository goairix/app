package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/goairix/app/internal/di"
	"github.com/goairix/app/internal/di/provider"
	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/lifecycle"
	"github.com/goairix/app/internal/infrastructure/pkg/logger"
	"github.com/goairix/app/internal/infrastructure/server"
)

const (
	defaultDrainPropagationWait = 6 * time.Second
	defaultShutdownBudget       = 45 * time.Second
)

func run(ctx context.Context) (err error) {
	runCtx, stop := context.WithCancelCause(ctx)
	// Start the cleanup clock on the first signal or listener failure, even while
	// a Register call is still returning its handle.
	stopping := make(chan time.Time, 1)
	context.AfterFunc(runCtx, func() { stopping <- time.Now() })
	defer stop(nil)

	app, err := di.InitApp(runCtx)
	if err != nil {
		return fmt.Errorf("应用初始化失败: %w", err)
	}

	drainWait := resolveDrainPropagationWait(app.Config)
	opts := lifecycle.Options{
		DisableProbe:          app.HealthServer == nil,
		DeregisterTimeout:     5 * time.Second,
		DrainPropagationWait:  drainWait,
		IngressDrainTimeout:   30 * time.Second,
		BackgroundWaitTimeout: 5 * time.Second,
		CleanupTimeout:        10 * time.Second,
	}
	if app.HealthServer != nil {
		opts.Probe = app.HealthServer.Probe()
	}
	mgr := lifecycle.NewManagerWithContext(runCtx, opts)

	// Cleanup hooks are registered upfront so partial startup failures still release
	// resources and flush telemetry in strict dependency order.
	mgr.OnCleanup("app-resources", app.CloseResources)
	mgr.OnCleanup("telemetry-flush", app.ShutdownMonitor)

	defer func() {
		stop(err)
		budget := defaultShutdownBudget
		if drainWait > 0 {
			budget += drainWait
		}
		total, cancel := context.WithDeadline(context.WithoutCancel(ctx), (<-stopping).Add(budget))
		defer cancel()
		if ctx.Err() != nil && errors.Is(err, context.Canceled) {
			err = nil
		}
		err = errors.Join(err, mgr.ShutdownWithContext(total))
	}()

	if app.HealthServer != nil {
		if err = mgr.StartProbe(); err != nil {
			return fmt.Errorf("%s 服务启动失败: %w", app.HealthServer.Name(), err)
		}
		logger.Info(
			runCtx,
			app.HealthServer.Name()+" 服务已启动",
			logger.AddField("addr", app.HealthServer.Addr()),
		)
	}

	pubs, err := provider.NewPublications(runCtx, app.Config)
	if err != nil {
		return err
	}
	mgr.OnDeregister("publications-withdraw", pubs.Withdraw)

	for _, svc := range app.Servers() {
		if svc == app.HealthServer {
			continue
		}
		if err = context.Cause(runCtx); err != nil {
			return err
		}
		if err = svc.Start(); err != nil {
			return fmt.Errorf("%s 服务启动失败: %w", svc.Name(), err)
		}
		mgr.OnDrain(svc.Name(), svc.Stop)
		switch svc {
		case app.HTTPServer:
			err = publishWhenReady(
				runCtx,
				stop,
				svc.Name(),
				app.HTTPServer.Serving(),
				func(pubCtx context.Context) error {
					return pubs.PublishHTTP(pubCtx, svc.Addr())
				},
			)
		case app.GRPCServer:
			mgr.OnDeregister("grpc-drain", app.GRPCServer.Drain)
			err = publishWhenReady(
				runCtx,
				stop,
				svc.Name(),
				app.GRPCServer.Serving(),
				func(pubCtx context.Context) error {
					return pubs.PublishGRPC(pubCtx, svc.Addr(), app.GRPCServer.Services(), nil)
				},
			)
		}
		if err != nil {
			return err
		}
		logger.Info(
			runCtx,
			svc.Name()+" 服务已启动",
			logger.AddField("addr", svc.Addr()),
		)
	}

	if err = app.StartConfigWatcher(mgr.Context()); err != nil {
		return fmt.Errorf("配置热更新启动失败: %w", err)
	}

	// 所有监听端口就绪并完成注册发布后再标记 /readyz=200，消除冷启动 502。
	mgr.MarkReady()

	<-runCtx.Done()
	if ctx.Err() != nil {
		logger.Info(ctx, "正在关闭服务...")
		return nil
	}
	return context.Cause(runCtx)
}

func resolveDrainPropagationWait(cfg *config.Config) time.Duration {
	if raw := strings.TrimSpace(os.Getenv("LIFECYCLE_DRAIN_PROPAGATION_WAIT")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil {
			if d <= 0 {
				return -1
			}
			return d
		}
	}
	if cfg != nil && (cfg.Gateway.Enabled || cfg.PublishGRPC()) {
		return defaultDrainPropagationWait
	}
	return -1
}

// shutdown withdraws endpoints before draining requests, and gives telemetry the
// remainder of the same deadline. Short budgets still leave time for each phase.
func shutdown(
	total context.Context,
	started []server.Server,
	withdraw func(context.Context) error,
	closeResources func(context.Context) error,
	flush func(context.Context) error,
) error {
	deregisterTimeout := 5 * time.Second
	ingressTimeout := 30 * time.Second
	cleanupTimeout := 10 * time.Second
	if deadline, hasDeadline := total.Deadline(); hasDeadline {
		remaining := max(0, time.Until(deadline))
		deregisterTimeout = min(5*time.Second, max(time.Millisecond, remaining/4))
		reserve := min(5*time.Second, max(time.Millisecond, remaining/8))
		workBudget := max(time.Millisecond, remaining-deregisterTimeout-reserve)
		ingressTimeout = max(time.Millisecond, workBudget*3/4)
		cleanupTimeout = max(time.Millisecond, remaining-deregisterTimeout-ingressTimeout)
	}

	mgr := lifecycle.NewManager(lifecycle.Options{
		DisableProbe:          true,
		DeregisterTimeout:     deregisterTimeout,
		DrainPropagationWait:  -1,
		IngressDrainTimeout:   ingressTimeout,
		BackgroundWaitTimeout: time.Second,
		CleanupTimeout:        cleanupTimeout,
	})
	if withdraw != nil {
		mgr.OnDeregister("withdraw", withdraw)
	}
	for _, svc := range started {
		mgr.OnDrain(svc.Name(), svc.Stop)
	}
	if closeResources != nil {
		mgr.OnCleanup("resources", closeResources)
	}
	if flush != nil {
		mgr.OnCleanup("telemetry", flush)
	}
	return mgr.ShutdownWithContext(total)
}

func Execute() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	err := run(ctx)
	stop()
	if err != nil {
		log.Fatal(err)
	}
}

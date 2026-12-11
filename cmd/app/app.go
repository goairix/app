package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/goairix/app/internal/di"
	"github.com/goairix/app/internal/di/provider"
	"github.com/goairix/app/internal/infrastructure/pkg/logger"
	"github.com/goairix/app/internal/infrastructure/server"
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
	var started []server.Server
	var pubs *provider.Publications
	defer func() {
		stop(err)
		total, cancel := context.WithDeadline(context.WithoutCancel(ctx), (<-stopping).Add(45*time.Second))
		defer cancel()
		if ctx.Err() != nil && errors.Is(err, context.Canceled) {
			err = nil
		}
		err = errors.Join(
			err,
			shutdown(
				total,
				started,
				pubs.Withdraw,
				app.CloseResources,
				app.ShutdownMonitor,
			),
		)
	}()
	pubs, err = provider.NewPublications(runCtx, app.Config)
	if err != nil {
		return err
	}
	for _, svc := range app.Servers() {
		if err := context.Cause(runCtx); err != nil {
			return err
		}
		if err := svc.Start(); err != nil {
			return fmt.Errorf("%s 服务启动失败: %w", svc.Name(), err)
		}
		started = append(started, svc)
		switch svc {
		case app.HTTPServer:
			err = publishWhenReady(
				runCtx,
				stop,
				svc.Name(),
				app.HTTPServer.Serving(),
				func(ctx context.Context) error {
					return pubs.PublishHTTP(ctx, svc.Addr())
				},
			)
		case app.GRPCServer:
			err = publishWhenReady(
				runCtx,
				stop,
				svc.Name(),
				app.GRPCServer.Serving(),
				func(ctx context.Context) error {
					return pubs.PublishGRPC(ctx, svc.Addr(), app.GRPCServer.Services(), nil)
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
	if err := app.StartConfigWatcher(runCtx); err != nil {
		return fmt.Errorf("配置热更新启动失败: %w", err)
	}
	<-runCtx.Done()
	if ctx.Err() != nil {
		logger.Info(ctx, "正在关闭服务...")
		return nil
	}
	return context.Cause(runCtx)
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
	deadline, hasDeadline := total.Deadline()
	withdrawCtx := total
	var cancel context.CancelFunc
	if hasDeadline {
		withdrawCtx, cancel = context.WithTimeout(total, min(5*time.Second, max(0, time.Until(deadline)/4)))
	}
	withdrawErr := withdraw(withdrawCtx)
	if cancel != nil {
		cancel()
	}

	work := total
	var cancelWork context.CancelFunc
	var workDeadline time.Time
	if hasDeadline {
		reserve := min(5*time.Second, max(0, time.Until(deadline)/8))
		workDeadline = deadline.Add(-reserve)
		work, cancelWork = context.WithDeadline(total, workDeadline)
		defer cancelWork()
	}

	// 并行停止服务并为其分配独立子预算，避免单个卡死服务饿死后续服务与资源释放。
	var stopErr error
	if len(started) > 0 {
		stopCtx := work
		var cancelStop context.CancelFunc
		if hasDeadline {
			remaining := max(0, time.Until(workDeadline))
			serverBudget := remaining * 3 / 4
			if serverBudget <= 0 {
				serverBudget = remaining
			}
			stopCtx, cancelStop = context.WithTimeout(work, serverBudget)
		}
		errs := make([]error, len(started))
		var wg sync.WaitGroup
		for i, svc := range started {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if e := svc.Stop(stopCtx); e != nil {
					errs[i] = fmt.Errorf("停止 %s: %w", svc.Name(), e)
				}
			}()
		}
		stopDone := make(chan struct{})
		go func() {
			wg.Wait()
			close(stopDone)
		}()
		select {
		case <-stopDone:
			stopErr = errors.Join(errs...)
		case <-stopCtx.Done():
			stopErr = stopCtx.Err()
		}
		if cancelStop != nil {
			cancelStop()
		}
	}

	resDone := make(chan error, 1)
	go func() {
		resDone <- closeResources(work)
	}()
	var resErr error
	select {
	case resErr = <-resDone:
	case <-work.Done():
		resErr = work.Err()
	}
	return errors.Join(withdrawErr, stopErr, resErr, flush(total))
}

func Execute() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	err := run(ctx)
	stop()
	if err != nil {
		log.Fatal(err)
	}
}

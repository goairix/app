package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/goairix/app/internal/di"
	"github.com/goairix/app/internal/di/provider"
	"github.com/goairix/app/internal/infrastructure/pkg/logger"
	"github.com/goairix/app/internal/infrastructure/server"
)

func run(ctx context.Context) (err error) {
	app, err := di.InitApp(ctx)
	if err != nil {
		return fmt.Errorf("应用初始化失败: %w", err)
	}

	var started []server.Server
	defer func() { err = errors.Join(err, shutdown(ctx, app, started)) }()

	if err := app.StartConfigWatcher(ctx); err != nil {
		return fmt.Errorf("配置热更新启动失败: %w", err)
	}
	for _, svc := range []server.Server{app.EventServer, app.GRPCServer, app.HTTPServer, app.WSServer, app.HealthServer} {
		if !svc.IsEnabled() {
			continue
		}
		if err := svc.Start(); err != nil {
			return fmt.Errorf("%s 服务启动失败: %w", svc.Name(), err)
		}
		started = append(started, svc)
		logger.Info(ctx, svc.Name()+" 服务已启动", logger.AddField("addr", svc.Addr()))
	}
	registry, err := provider.RegisterGateway(ctx, app.Config, app.HTTPServer.Addr())
	if err != nil {
		return fmt.Errorf("网关注册失败: %w", err)
	}
	if registry != nil {
		// Withdraw the instance before the deferred server shutdown starts.
		defer func() { err = errors.Join(err, registry.Close()) }()
	}
	select {
	case err := <-app.GRPCServer.ServeError():
		return err
	case <-ctx.Done():
		logger.Info(ctx, "正在关闭服务...")
		return nil
	}
}

func shutdown(ctx context.Context, app *di.App, started []server.Server) error {
	total, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
	defer cancel()
	work, cancelWork := context.WithTimeout(total, 40*time.Second)
	defer cancelWork()
	done := make(chan error, 1)
	go func() {
		var closeErr error
		for _, svc := range slices.Backward(started) {
			if e := svc.Stop(work); e != nil {
				closeErr = errors.Join(closeErr, fmt.Errorf("停止 %s: %w", svc.Name(), e))
			}
		}
		done <- errors.Join(closeErr, app.CloseResources(work))
	}()
	var err error
	select {
	case closeErr := <-done:
		err = closeErr
	case <-work.Done():
		err = work.Err()
	}
	return errors.Join(err, app.Monitor.Shutdown(total))
}

func Execute() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	err := run(ctx)
	stop()
	if err != nil {
		log.Fatal(err)
	}
}

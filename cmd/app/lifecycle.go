package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/goairix/app/internal/infrastructure/server"
)

// publishWhenReady keeps observing Serve while publication and later startup steps run.
func publishWhenReady(
	ctx context.Context,
	cancel context.CancelCauseFunc,
	name string,
	process *server.Serving,
	publish func(context.Context) error,
) error {
	stopped := func() error {
		err := process.Err()
		if err == nil {
			err = errors.New("listener exited")
		}
		return fmt.Errorf("%s Serve: %w", name, err)
	}
	go func() {
		select {
		case <-ctx.Done():
		case <-process.Done:
			cancel(stopped())
		}
	}()
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-process.Done:
		err := stopped()
		cancel(err)
		return err
	case <-process.Ready:
	}
	// Ready and Done can both be closed if Serve failed during startup.
	select {
	case <-process.Done:
		err := stopped()
		cancel(err)
		return err
	default:
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	if err := publish(ctx); err != nil {
		if cause := context.Cause(ctx); cause != nil {
			return cause
		}
		return err
	}
	return context.Cause(ctx)
}

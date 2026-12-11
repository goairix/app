package retry

import (
	"context"
	"time"
)

// Invoke 重试执行 tryFunc，直到成功或达到最大次数。
func Invoke(tryFunc func() error, opts ...Option) {
	_ = InvokeContext(context.Background(), tryFunc, opts...)
}

// InvokeContext 支持上下文取消的重试执行，按失败后的相对退避间隔等待。
func InvokeContext(ctx context.Context, tryFunc func() error, opts ...Option) error {
	options := defaultRetryOptions()
	for _, opt := range opts {
		opt.apply(options)
	}

	var lastErr error
	for attempt := 0; attempt < options.retryNum; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		lastErr = tryFunc()
		if lastErr == nil {
			return nil
		}
		if attempt+1 >= options.retryNum {
			break
		}
		if options.waitTimeFunc == nil {
			continue
		}
		// 保持与 option.go 约定一致：传入 1-based 已重试次数（1, 2, ...）。
		wait := options.waitTimeFunc(attempt + 1)
		if wait <= 0 {
			continue
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return lastErr
}

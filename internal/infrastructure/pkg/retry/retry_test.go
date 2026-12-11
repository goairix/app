package retry

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestInvokeContextBackoffAndCancel(t *testing.T) {
	t.Run("respects backoff after slow attempt", func(t *testing.T) {
		attempts := 0
		start := time.Now()
		err := InvokeContext(
			t.Context(),
			func() error {
				attempts++
				if attempts == 1 {
					// 模拟耗时大于退避间隔的失败调用，后续重试不应退化为零延迟。
					time.Sleep(40 * time.Millisecond)
					return errors.New("temporary")
				}
				return nil
			},
			WithRetryNum(3),
			WithRetryWaitTimeFunc(func(int) time.Duration { return 30 * time.Millisecond }),
		)
		require.NoError(t, err)
		require.Equal(t, 2, attempts)
		require.GreaterOrEqual(t, time.Since(start), 65*time.Millisecond)
	})

	t.Run("stops promptly on context cancellation", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
		defer cancel()
		err := InvokeContext(
			ctx,
			func() error { return errors.New("always fails") },
			WithRetryNum(5),
			WithRetryWaitTimeFunc(func(int) time.Duration { return 5 * time.Second }),
		)
		require.ErrorIs(t, err, context.DeadlineExceeded)
	})

	t.Run("passes 1-based retry count and tolerates nil waitTimeFunc", func(t *testing.T) {
		var seen []int
		err := InvokeContext(
			t.Context(),
			func() error { return errors.New("fail") },
			WithRetryNum(3),
			WithRetryWaitTimeFunc(func(n int) time.Duration {
				seen = append(seen, n)
				return time.Millisecond
			}),
		)
		require.Error(t, err)
		require.Equal(t, []int{1, 2}, seen)

		err = InvokeContext(
			t.Context(),
			func() error { return errors.New("fail") },
			WithRetryNum(2),
			WithRetryWaitTimeFunc(nil),
		)
		require.Error(t, err)
	})
}

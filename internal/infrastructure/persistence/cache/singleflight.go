package cache

import (
	"context"
	"errors"

	"golang.org/x/sync/singleflight"
)

// SFGroup merges loads for the same key within one cache instance.
type SFGroup[T any] struct {
	g singleflight.Group
}

// errLeaderCanceled lets live waiters elect a new loader after the first caller leaves.
var errLeaderCanceled = errors.New("cache loader's request was canceled")

// loadPanic carries a loader panic back to request-level recovery.
type loadPanic struct{ cause any }

// Do ties each wait and the elected loader to their respective request contexts.
func (s *SFGroup[T]) Do(ctx context.Context, key string, fn func() (T, error)) (T, error) {
	var zero T
	for ctx.Err() == nil {
		done := s.g.DoChan(key, func() (result any, err error) {
			defer func() {
				if cause := recover(); cause != nil {
					result = loadPanic{cause}
				}
			}()
			value, err := fn()
			if err != nil && errors.Is(err, ctx.Err()) {
				return nil, errLeaderCanceled
			}
			return &value, err
		})
		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case result := <-done:
			if errors.Is(result.Err, errLeaderCanceled) {
				continue
			}
			if result.Err != nil {
				return zero, result.Err
			}
			if p, ok := result.Val.(loadPanic); ok {
				panic(p.cause)
			}
			return *result.Val.(*T), nil
		}
	}
	return zero, ctx.Err()
}

func (s *SFGroup[T]) Forget(key string) {
	s.g.Forget(key)
}

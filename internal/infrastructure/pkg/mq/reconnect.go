package mq

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	mqv2 "github.com/goairix/mq/v2"
)

type preparedBackend interface {
	backend
	Prepare(context.Context, mqv2.Subscription) error
}

type connectionState struct {
	adapter         preparedBackend
	isClosed        func() bool
	closeConnection func() error
}

func (s *connectionState) close(ctx context.Context) error {
	var adapterErr error
	if s.adapter != nil {
		adapterErr = s.adapter.Close(ctx)
	}
	var connectionErr error
	if s.closeConnection != nil {
		connectionErr = s.closeConnection()
	}
	return errors.Join(adapterErr, connectionErr)
}

// reconnectAttempt publishes one dial result to all callers waiting on done.
type reconnectAttempt struct {
	done  chan struct{}
	state *connectionState
	err   error
}

// reconnectingBackend rebuilds a RabbitMQ adapter after its connection closes.
// It never retries a publish because the previous outcome may be unknown.
type reconnectingBackend struct {
	mu         sync.Mutex
	factory    func() (*connectionState, error)
	current    *connectionState
	pending    *reconnectAttempt
	retryAfter time.Time // Earliest next dial after a failure.
	lastError  error
	closed     bool
}

func newReconnectingBackend(factory func() (*connectionState, error)) (*reconnectingBackend, error) {
	state, err := factory()
	if err != nil {
		return nil, err
	}
	if state == nil || state.adapter == nil {
		return nil, fmt.Errorf("MQ connection factory returned no adapter")
	}
	return &reconnectingBackend{factory: factory, current: state}, nil
}

// currentState starts at most one dial. Each caller can abandon its own wait.
func (b *reconnectingBackend) currentState(ctx context.Context) (*connectionState, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, mqv2.ErrClosed
	}
	if state := b.current; state != nil && (state.isClosed == nil || !state.isClosed()) {
		b.mu.Unlock()
		return state, nil
	}
	if time.Now().Before(b.retryAfter) {
		err := b.lastError
		b.mu.Unlock()
		return nil, err
	}
	call := b.pending
	if call == nil {
		call = &reconnectAttempt{done: make(chan struct{})}
		b.pending = call
		go b.reconnect(call)
	}
	b.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-call.done:
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return call.state, call.err
	}
}

// reconnect owns the newly dialed connection until it installs it under the lock.
// If Close won the race, Close already released the waiters and owns the old state.
func (b *reconnectingBackend) reconnect(call *reconnectAttempt) {
	fresh, err := b.factory()
	if err != nil {
		err = fmt.Errorf("reconnect MQ: %w", err)
	} else if fresh == nil || fresh.adapter == nil {
		err = errors.New("MQ connection factory returned no adapter")
	}

	discard := fresh
	b.mu.Lock()
	if !b.closed {
		if err == nil {
			discard, b.current = b.current, fresh
			call.state = fresh
		} else {
			b.retryAfter = time.Now().Add(time.Second)
		}
		b.lastError = err
		call.err = err
		b.pending = nil
		close(call.done)
	}
	b.mu.Unlock()

	if discard != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := discard.close(ctx); err != nil {
			slog.Warn("关闭旧 MQ 连接失败", "error", err)
		}
	}
}

func (b *reconnectingBackend) Publish(ctx context.Context, msg mqv2.Message) error {
	state, err := b.currentState(ctx)
	if err != nil {
		return err
	}
	return state.adapter.Publish(ctx, msg)
}

func (b *reconnectingBackend) Prepare(ctx context.Context, sub mqv2.Subscription) error {
	state, err := b.currentState(ctx)
	if err != nil {
		return err
	}
	return state.adapter.Prepare(ctx, sub)
}

func (b *reconnectingBackend) Run(ctx context.Context, sub mqv2.Subscription, handler mqv2.Handler) error {
	state, err := b.currentState(ctx)
	if err != nil {
		return err
	}
	return state.adapter.Run(ctx, sub, handler)
}

func (b *reconnectingBackend) Close(ctx context.Context) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	if b.pending != nil {
		b.pending.err = mqv2.ErrClosed
		close(b.pending.done)
		b.pending = nil
	}
	state := b.current
	b.current = nil
	b.mu.Unlock()
	if state == nil {
		return nil
	}
	return state.close(ctx)
}

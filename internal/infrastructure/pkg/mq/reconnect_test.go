package mq

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	mqv2 "github.com/goairix/mq/v2"
)

func TestReconnectSharesDialAndBacksOffAfterFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dialErr := errors.New("broker unreachable")
		var attempts atomic.Int32
		release := make(chan struct{})
		b, err := newReconnectingBackend(func() (*connectionState, error) {
			switch attempts.Add(1) {
			case 1:
				return &connectionState{adapter: new(reconnectTestBackend), isClosed: func() bool { return true }}, nil
			case 2:
				<-release
				return nil, dialErr
			default:
				return &connectionState{adapter: new(reconnectTestBackend)}, nil
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		first := make(chan error, 1)
		go func() { first <- b.Prepare(ctx, mqv2.Subscription{}) }()
		synctest.Wait()
		const others = 8
		results := make(chan error, others)
		for range others {
			go func() { results <- b.Publish(t.Context(), mqv2.Message{}) }()
		}
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case err := <-first:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled caller returned %v", err)
			}
		default:
			close(release)
			t.Fatal("canceled caller is blocked on dial")
		}
		close(release)
		for range others {
			if err := <-results; !errors.Is(err, dialErr) {
				t.Fatalf("expected shared dial error, got %v", err)
			}
		}
		if err := b.Prepare(t.Context(), mqv2.Subscription{}); !errors.Is(err, dialErr) {
			t.Fatalf("expected dial error during backoff, got %v", err)
		}
		if n := attempts.Load(); n != 2 {
			t.Fatalf("made %d attempts before retry was due", n)
		}
		time.Sleep(time.Second)
		if err := b.Publish(t.Context(), mqv2.Message{}); err != nil || attempts.Load() != 3 {
			t.Fatalf("retry returned %v after %d attempts", err, attempts.Load())
		}
	})
}

func TestCloseDuringReconnectReleasesWaitersAndBothConnections(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var attempts, oldClosed, newClosed atomic.Int32
		release := make(chan struct{})
		b, err := newReconnectingBackend(func() (*connectionState, error) {
			state := &connectionState{adapter: new(reconnectTestBackend)}
			if attempts.Add(1) == 1 {
				state.isClosed = func() bool { return true }
				state.closeConnection = func() error { oldClosed.Add(1); return nil }
			} else {
				<-release
				state.closeConnection = func() error { newClosed.Add(1); return nil }
			}
			return state, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		result := make(chan error, 1)
		go func() { result <- b.Run(t.Context(), mqv2.Subscription{}, nil) }()
		synctest.Wait()
		if err := b.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := <-result; !errors.Is(err, mqv2.ErrClosed) {
			t.Fatalf("waiting consumer returned %v", err)
		}
		close(release)
		synctest.Wait()
		if oldClosed.Load() != 1 || newClosed.Load() != 1 {
			t.Fatalf("closed old=%d new=%d", oldClosed.Load(), newClosed.Load())
		}
		if err := b.Publish(t.Context(), mqv2.Message{}); !errors.Is(err, mqv2.ErrClosed) {
			t.Fatalf("late connection became available after shutdown: %v", err)
		}
	})
}

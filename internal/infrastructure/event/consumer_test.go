package event

import (
	"context"
	"errors"
	"sync"
	"testing"

	mqv2 "github.com/goairix/mq/v2"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

type stubHandler struct {
	types []string
	fn    func(context.Context, any) error
}

func (h stubHandler) Handle(ctx context.Context, evt any) error { return h.fn(ctx, evt) }

func (h stubHandler) InterestedEventTypes() []string { return h.types }

type blockingQueue struct {
	prepareStarted chan struct{}
	releasePrepare chan struct{}
}

func (q *blockingQueue) Prepare(ctx context.Context, _ mqv2.Subscription) error {
	select {
	case q.prepareStarted <- struct{}{}:
	default:
	}
	select {
	case <-q.releasePrepare:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (q *blockingQueue) Run(ctx context.Context, _ mqv2.Subscription, _ mqv2.Handler) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestHandleMessageMarksPermanentErrors(t *testing.T) {
	svc := NewEventConsumerService(nil, zap.NewNop())
	require.NoError(t, svc.SubscribeHandler(stubHandler{
		types: []string{"test.event"},
		fn: func(context.Context, any) error {
			return mqv2.Permanent(errors.New("bad schema"))
		},
	}))

	// 畸形 JSON 应标记为 Permanent，防止毒丸消息无限重试。
	parseErr := svc.handleMessage(t.Context(), mqv2.Message{
		Topic:   "test.event",
		Payload: []byte("{invalid-json"),
	})
	require.Error(t, parseErr)
	require.True(t, mqv2.IsPermanent(parseErr))

	// 处理器返回的 Permanent 错误链不能被 %v 破坏。
	handlerErr := svc.handleMessage(t.Context(), mqv2.Message{
		Topic:   "test.event",
		Payload: []byte(`{"type":"test.event","data":{"ok":true}}`),
	})
	require.Error(t, handlerErr)
	require.True(t, mqv2.IsPermanent(handlerErr))
}

func TestConsumerStartRejectsConcurrentStart(t *testing.T) {
	q := &blockingQueue{
		prepareStarted: make(chan struct{}, 1),
		releasePrepare: make(chan struct{}),
	}
	svc := NewEventConsumerService(q, zap.NewNop())
	require.NoError(t, svc.SubscribeHandler(stubHandler{
		types: []string{"test.event"},
		fn:    func(context.Context, any) error { return nil },
	}))

	var wg sync.WaitGroup
	wg.Add(1)
	var firstErr error
	go func() {
		defer wg.Done()
		firstErr = svc.Start(t.Context())
	}()
	<-q.prepareStarted
	secondErr := svc.Start(t.Context())
	require.Error(t, secondErr)

	close(q.releasePrepare)
	wg.Wait()
	require.NoError(t, firstErr)
	require.NoError(t, svc.Stop(t.Context()))
}

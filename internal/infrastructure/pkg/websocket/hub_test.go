package websocket

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/goairix/app/internal/infrastructure/pkg/websocket/message"
)

func TestSendMessageStopsOnCanceledClient(t *testing.T) {
	h := NewHub(noop.NewTracerProvider().Tracer("test"))
	ctx, cancel := context.WithCancel(t.Context())
	c := &Client{
		hub:      h,
		ctx:      ctx,
		cancel:   cancel,
		send:     make(chan message.Message, 1),
		clientID: "c1",
	}
	c.send <- message.Message{Type: message.TypeMessage, Data: "filled"}

	h.mu.Lock()
	h.clients["c1"] = c
	h.mu.Unlock()

	cancel()
	err := h.SendMessage("c1", message.TypeMessage, "next")
	require.ErrorIs(t, err, context.Canceled)
}

type drainTestHandler struct {
	onText       func(ctx context.Context, clientID, userID string, data []byte) error
	disconnected atomic.Int32
}

func (h *drainTestHandler) Text(ctx context.Context, clientID, userID string, data []byte) error {
	if h.onText != nil {
		return h.onText(ctx, clientID, userID, data)
	}
	return nil
}

func (h *drainTestHandler) Binary(context.Context, string, string, []byte) error { return nil }

func (h *drainTestHandler) Disconnect(string) { h.disconnected.Add(1) }

func TestHubDrainFinishesInFlightFlushesQueueAndSendsGoingAway(t *testing.T) {
	h := NewHub(noop.NewTracerProvider().Tracer("test"))
	entered := make(chan struct{})
	release := make(chan struct{})
	var handlerCtxErr atomic.Value

	handler := &drainTestHandler{
		onText: func(ctx context.Context, clientID, _ string, _ []byte) error {
			close(entered)
			<-release
			if err := ctx.Err(); err != nil {
				handlerCtxErr.Store(err)
			}
			require.NoError(t, h.SendMessage(clientID, message.TypeMessage, "reply-1"))
			require.NoError(t, h.SendMessage(clientID, message.TypeMessage, "reply-2"))
			return nil
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.Serve(w, r, func(*http.Request) (string, error) { return "u1", nil }, handler)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	defer func() { _ = conn.Close() }()

	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte("hello")))
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("handler did not start")
	}

	// Start graceful drain while the in-flight handler is still running.
	drainCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := h.Drain(drainCtx)

	// New handshakes during drain must be rejected with 503.
	_, rejResp, dialErr := websocket.DefaultDialer.Dial(wsURL, nil)
	require.Error(t, dialErr)
	require.NotNil(t, rejResp)
	require.Equal(t, http.StatusServiceUnavailable, rejResp.StatusCode)
	require.NoError(t, rejResp.Body.Close())

	// Release the in-flight handler and verify both replies + RFC 6455 1001 GoingAway arrive.
	close(release)

	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	var got []string
	for len(got) < 2 {
		var msg message.Message
		require.NoError(t, conn.ReadJSON(&msg))
		if msg.Type == message.TypeMessage {
			got = append(got, msg.Data)
		}
	}
	require.Equal(t, []string{"reply-1", "reply-2"}, got)
	require.Nil(t, handlerCtxErr.Load(), "in-flight handler context must not be canceled during drain")

	// Next read must observe RFC 6455 1001 CloseGoingAway.
	_, _, closeErr := conn.ReadMessage()
	require.True(t, websocket.IsCloseError(closeErr, websocket.CloseGoingAway), "expected 1001 CloseGoingAway, got: %v", closeErr)

	// Echo close / close client socket so server drain completes immediately.
	_ = conn.Close()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Hub.Drain did not finish after client closed")
	}
	require.Equal(t, int32(1), handler.disconnected.Load())
}

func TestHubDrainForceClosesWhenContextExpires(t *testing.T) {
	h := NewHub(noop.NewTracerProvider().Tracer("test"))
	entered := make(chan struct{})
	handler := &drainTestHandler{
		onText: func(ctx context.Context, _, _ string, _ []byte) error {
			close(entered)
			<-ctx.Done()
			return ctx.Err()
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.Serve(w, r, func(*http.Request) (string, error) { return "u1", nil }, handler)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	defer func() { _ = conn.Close() }()

	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte("stuck")))
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("handler did not start")
	}

	drainCtx, cancel := context.WithTimeout(t.Context(), 80*time.Millisecond)
	defer cancel()
	done := h.Drain(drainCtx)

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Hub.Drain did not force-close after context deadline")
	}
	require.Equal(t, int32(1), handler.disconnected.Load())
}

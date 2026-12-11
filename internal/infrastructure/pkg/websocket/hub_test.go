package websocket

import (
	"context"
	"testing"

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

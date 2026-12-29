package websocket

import (
	"context"
	"sync"
	"time"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/metrics"
)

// MessageHandler handles frames serially on each connection and releases its sessions.
type MessageHandler interface {
	Text(ctx context.Context, clientID, userID string, data []byte) error
	Binary(ctx context.Context, clientID, userID string, data []byte) error
	Disconnect(clientID string)
}

// Hub owns the connections of one listener. The wait group includes handshakes,
// client readers, and their child writers and session cleanup.
type Hub struct {
	mu                    sync.Mutex
	clients               map[string]*Client
	stopped               bool
	handlers              sync.WaitGroup
	done                  chan struct{}
	tracer                trace.Tracer
	connectionsTotal      metric.Int64Counter
	messagesReceivedTotal metric.Int64Counter
	messagesSentTotal     metric.Int64Counter
	errorsTotal           metric.Int64Counter
	registration          metric.Registration
}

// NewHub constructs a hub with no background tasks. Each HTTP handler owns a client.
func NewHub(tracer trace.Tracer) *Hub {
	return &Hub{
		clients: make(map[string]*Client),
		done:    make(chan struct{}),
		tracer:  tracer,
	}
}

// Drain rejects new handshakes, lets in-flight message handlers finish and flush queued
// outbound messages, sends RFC 6455 1001 CloseGoingAway to active clients, and force-closes
// any remaining connections if ctx expires. The returned channel closes after every admitted
// handshake, connection, and Disconnect cleanup has returned.
func (h *Hub) Drain(ctx context.Context) <-chan struct{} {
	grace := defaultCloseGrace
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 {
			grace = min(defaultCloseGrace, max(50*time.Millisecond, remaining/4))
		} else {
			grace = 0
		}
	}

	h.mu.Lock()
	first := !h.stopped
	h.stopped = true
	clients := make([]*Client, 0, len(h.clients))
	for _, c := range h.clients {
		clients = append(clients, c)
	}
	h.mu.Unlock()

	if ctx.Err() != nil {
		for _, c := range clients {
			c.close()
		}
	} else {
		for _, c := range clients {
			c.startDrain(grace)
		}
		go func() {
			select {
			case <-h.done:
			case <-ctx.Done():
				h.mu.Lock()
				remaining := make([]*Client, 0, len(h.clients))
				for _, c := range h.clients {
					remaining = append(remaining, c)
				}
				h.mu.Unlock()
				for _, c := range remaining {
					c.close()
				}
			}
		}()
	}

	if first {
		go func() {
			h.handlers.Wait()
			if h.registration != nil {
				_ = h.registration.Unregister()
			}
			close(h.done)
		}()
	}
	return h.done
}

// Stop rejects new handshakes and immediately cancels pending I/O. The channel closes after
// every admitted handshake, connection and its recognition tasks have returned.
func (h *Hub) Stop() <-chan struct{} {
	h.mu.Lock()
	first := !h.stopped
	h.stopped = true
	clients := make([]*Client, 0, len(h.clients))
	for _, c := range h.clients {
		clients = append(clients, c)
	}
	h.mu.Unlock()

	for _, c := range clients {
		c.close()
	}
	if first {
		go func() {
			h.handlers.Wait()
			if h.registration != nil {
				_ = h.registration.Unregister()
			}
			close(h.done)
		}()
	}
	return h.done
}

// InitMetrics registers measurements for this hub until Stop completes.
func (h *Hub) InitMetrics() {
	meter := metrics.Meter()
	if meter == nil {
		return
	}
	conns, _ := meter.Int64ObservableGauge("websocket.server.connections", metric.WithUnit("{connection}"))
	pending, _ := meter.Int64ObservableGauge("websocket.server.pending_messages", metric.WithUnit("{message}"))
	if conns != nil && pending != nil {
		h.registration, _ = meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			var queued int
			for _, c := range h.clients {
				queued += len(c.send)
			}
			o.ObserveInt64(conns, int64(len(h.clients)))
			o.ObserveInt64(pending, int64(queued))
			return nil
		}, conns, pending)
	}
	h.connectionsTotal, _ = meter.Int64Counter(
		"websocket.server.connections_total",
		metric.WithUnit("{connection}"),
	)
	h.messagesReceivedTotal, _ = meter.Int64Counter(
		"websocket.server.messages.received_total",
		metric.WithUnit("{message}"),
	)
	h.messagesSentTotal, _ = meter.Int64Counter(
		"websocket.server.messages.sent_total",
		metric.WithUnit("{message}"),
	)
	h.errorsTotal, _ = meter.Int64Counter("websocket.server.errors_total", metric.WithUnit("{error}"))
}

package websocket

import (
	"fmt"
	"time"

	"github.com/goairix/app/internal/infrastructure/pkg/websocket/message"
)

const sendQueueTimeout = 5 * time.Second

// SendMessage queues a response until the client disconnects, accepts it, or times out.
func (h *Hub) SendMessage(clientID string, typ message.Type, data string) error {
	h.mu.Lock()
	c := h.clients[clientID]
	h.mu.Unlock()
	if c == nil {
		return fmt.Errorf("client not found: %s", clientID)
	}
	msg := message.Message{
		Type: typ,
		Data: data,
	}
	select {
	case <-c.ctx.Done():
		return c.ctx.Err()
	case c.send <- msg:
		return nil
	default:
	}
	timer := time.NewTimer(sendQueueTimeout)
	defer timer.Stop()
	select {
	case <-c.ctx.Done():
		return c.ctx.Err()
	case c.send <- msg:
		return nil
	case <-timer.C:
		return fmt.Errorf("client send buffer full: %s", clientID)
	}
}

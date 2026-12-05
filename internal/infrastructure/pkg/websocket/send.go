package websocket

import (
	"fmt"

	"github.com/goairix/app/internal/infrastructure/pkg/websocket/message"
)

// SendMessage queues a response until the client disconnects or its writer accepts it.
func (h *Hub) SendMessage(clientID string, typ message.Type, data string) error {
	h.mu.Lock()
	c := h.clients[clientID]
	h.mu.Unlock()
	if c == nil {
		return fmt.Errorf("client not found: %s", clientID)
	}
	select {
	case <-c.ctx.Done():
		return c.ctx.Err()
	case c.send <- message.Message{
		Type: typ,
		Data: data,
	}:
		return nil
	}
}

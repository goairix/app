package websocket

import (
	"context"
	"net/http"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"github.com/goairix/app/internal/infrastructure/pkg/logger"
	"github.com/goairix/app/internal/infrastructure/pkg/websocket/message"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	CheckOrigin:     func(*http.Request) bool { return true },
}

// Serve authenticates before upgrading, and owns the connection until its reader,
// writer and any active speech stream have stopped.
func (h *Hub) Serve(
	w http.ResponseWriter,
	r *http.Request,
	authenticate func(*http.Request) (string, error),
	handler MessageHandler,
) {
	h.mu.Lock()
	if h.stopped {
		h.mu.Unlock()
		http.Error(w, "Service Unavailable", http.StatusServiceUnavailable)
		return
	}
	h.handlers.Add(1)
	h.mu.Unlock()
	defer h.handlers.Done()
	userID, err := authenticate(r)
	if err != nil || userID == "" {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Context().Err() != nil {
		http.Error(w, "Service Unavailable", http.StatusServiceUnavailable)
		return
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	// Decouple upgraded connection lifetime from HTTP BaseContext cancellation so
	// graceful Hub.Drain can finish in-flight messages, flush queued sends, and emit
	// RFC 6455 1001 CloseGoingAway before cancelling the client context.
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	c := &Client{
		conn:     conn,
		handler:  handler,
		send:     make(chan message.Message, 128),
		hub:      h,
		userID:   userID,
		clientID: id.String(),
		ctx:      ctx,
		cancel:   cancel,
		drainCh:  make(chan struct{}),
		readDone: make(chan struct{}),
	}
	h.mu.Lock()
	if h.stopped {
		h.mu.Unlock()
		c.close()
		return
	}
	h.clients[c.clientID] = c
	h.mu.Unlock()
	if h.connectionsTotal != nil {
		h.connectionsTotal.Add(ctx, 1)
	}
	logger.Debug(
		ctx,
		"websocket.connection",
		logger.AddField("client_id", c.clientID),
		logger.AddField("user_id", userID),
	)
	written := make(chan struct{})
	go func() {
		defer close(written)
		defer c.close()
		c.writeMessage()
	}()
	defer func() {
		close(c.readDone)
		c.close()
		<-written
		handler.Disconnect(c.clientID)
		h.mu.Lock()
		delete(h.clients, c.clientID)
		h.mu.Unlock()
	}()
	c.readMessage()
}

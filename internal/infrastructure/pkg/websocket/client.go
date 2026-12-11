package websocket

import (
	"context"
	"time"

	"github.com/gorilla/websocket"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"

	"github.com/goairix/app/internal/infrastructure/pkg/logger"
	"github.com/goairix/app/internal/infrastructure/pkg/websocket/message"
)

const (
	writeWait      = 10 * time.Second
	pongWait       = 60 * time.Second
	pingPeriod     = 20 * time.Second
	maxMessageSize = 1024 * 1024
)

// Client belongs to a single Hub. Only the writer goroutine writes to the socket.
type Client struct {
	conn             *websocket.Conn
	hub              *Hub
	handler          MessageHandler
	ctx              context.Context
	cancel           context.CancelFunc
	send             chan message.Message
	userID, clientID string
}

func (c *Client) close() {
	c.cancel()
	_ = c.conn.Close()
}

func (c *Client) readMessage() {
	c.conn.SetReadLimit(maxMessageSize)
	_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(pongWait))
	})
	for {
		typ, data, err := c.conn.ReadMessage()
		if err != nil {
			expectedClose := c.ctx.Err() != nil || websocket.IsCloseError(
				err,
				websocket.CloseNormalClosure,
				websocket.CloseGoingAway,
			)
			if !expectedClose {
				c.recordError("read_message")
			}
			return
		}
		_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
		ctx, span := c.hub.tracer.Start(c.ctx, "websocket.ReadMessage")
		if c.hub.messagesReceivedTotal != nil {
			c.hub.messagesReceivedTotal.Add(
				ctx,
				1,
				metric.WithAttributes(attribute.Int("message_type", typ)),
			)
		}
		span.SetAttributes(attribute.Int("ws.message.type", typ), attribute.Int("ws.message.size", len(data)))
		handle := c.handler.Text
		label := "handler_text"
		if typ == websocket.BinaryMessage {
			handle = c.handler.Binary
			label = "handler_binary"
		}
		if err := handle(ctx, c.clientID, c.userID, data); err != nil {
			c.recordError(label)
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			logger.Error(ctx, "websocket message handler", logger.ErrorField(err))
		}
		span.End()
	}
}

func (c *Client) recordError(label string) {
	if c.hub.errorsTotal != nil {
		c.hub.errorsTotal.Add(
			c.ctx,
			1,
			metric.WithAttributes(attribute.String("type", label)),
		)
	}
}

// writeMessage serializes application frames, protocol pings, and heartbeats.
func (c *Client) writeMessage() {
	heartbeatTicker := time.NewTicker(5 * time.Second)
	defer heartbeatTicker.Stop()
	pingTicker := time.NewTicker(pingPeriod)
	defer pingTicker.Stop()
	for {
		var err error
		label := "write_message"
		select {
		case <-c.ctx.Done():
			return
		case msg := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			err = c.conn.WriteJSON(msg)
			if err == nil && c.hub.messagesSentTotal != nil {
				c.hub.messagesSentTotal.Add(c.ctx, 1)
			}
		case <-pingTicker.C:
			label = "ping"
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			err = c.conn.WriteMessage(websocket.PingMessage, nil)
		case <-heartbeatTicker.C:
			label = "heartbeat"
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			err = c.conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"heartbeat"}`))
		}
		if err != nil {
			c.recordError(label)
			logger.Debug(c.ctx, "websocket write", logger.ErrorField(err))
			return
		}
	}
}

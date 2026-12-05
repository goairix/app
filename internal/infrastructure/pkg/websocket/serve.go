package websocket

import (
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"go.opentelemetry.io/otel/trace"

	"github.com/goairix/app/internal/infrastructure/pkg/logger"
	"github.com/goairix/app/internal/infrastructure/pkg/websocket/message"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	CheckOrigin: func(r *http.Request) bool {
		return true
	},
}

// Serve 在升级连接前认证用户，认证失败的请求以 HTTP 401 结束。
func Serve(writer http.ResponseWriter, request *http.Request, tracer trace.Tracer, authenticate func(*http.Request) (string, error)) {
	userId, err := authenticate(request)
	if err != nil || userId == "" {
		http.Error(writer, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	conn, err := upgrader.Upgrade(writer, request, nil)
	if err != nil {
		return
	}

	// 注册 Client
	clientId, err := uuid.NewV7()
	if err != nil {
		clientId = uuid.New()
	}
	if connectionsTotal != nil {
		connectionsTotal.Add(request.Context(), 1)
	}
	client := &Client{
		conn:            conn,
		send:            make(chan message.WsMessage, bufferSize),
		userId:          userId,
		clientId:        clientId.String(),
		heartbeatTicker: time.NewTicker(time.Second * 5),
		tracer:          tracer,
	}
	client.conn.SetCloseHandler(closeHandler)

	// register 无缓冲，下面这一行会阻塞，直到 hub.run 中的 <-h.register 语句执行
	// 这样可以保证 register 成功之后才会启动读写协程
	HubBus.register <- client

	logger.Debug(request.Context(), "websocket.connection", logger.Field{Key: "client_id", Value: client.clientId}, logger.Field{Key: "user_id", Value: userId})

	// 启动读写协程
	go client.writeMessage()
	go client.readMessage()

	// 启动心跳协程
	go client.heartbeat()
}

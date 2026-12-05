package websocket

import (
	"net/http"
	"strings"

	"github.com/goairix/app/internal/application/passport/dto/command"
	"github.com/goairix/app/internal/application/passport/service"
	sharedErrors "github.com/goairix/app/internal/domain/shared/errors"
	"github.com/goairix/app/internal/infrastructure/pkg/websocket"
)

// WebSocket 消息处理聚合器
type WebSocket struct {
	passport             service.PassportApplicationService
	textMessageHandler   websocket.TextMessageHandler
	binaryMessageHandler websocket.BinaryMessageHandler
}

// NewWebSocket 配置握手认证和消息处理器。
func NewWebSocket(
	passport service.PassportApplicationService,
	textMessageHandler websocket.TextMessageHandler,
	binaryMessageHandler websocket.BinaryMessageHandler,
) *WebSocket {
	return &WebSocket{
		passport:             passport,
		textMessageHandler:   textMessageHandler,
		binaryMessageHandler: binaryMessageHandler,
	}
}

// Authenticate 从握手请求取出凭据，通过认证用例获取当前用户 ID。
func (ws *WebSocket) Authenticate(r *http.Request) (string, error) {
	var token string
	if headers := r.Header.Values("Authorization"); len(headers) > 0 {
		scheme, value, ok := strings.Cut(headers[0], " ")
		if len(headers) != 1 || !ok || !strings.EqualFold(scheme, "Bearer") {
			return "", sharedErrors.ErrCommonUnauthorized
		}
		token = strings.TrimSpace(value)
	} else {
		token = r.URL.Query().Get("token")
	}
	if token == "" {
		return "", sharedErrors.ErrCommonUnauthorized
	}

	user, err := ws.passport.VerifyToken(r.Context(), &command.VerifyTokenCommand{UserType: "user", Token: token})
	if err != nil {
		return "", err
	}
	id, ok := user["user_id"].(string)
	if !ok || id == "" {
		return "", sharedErrors.ErrCommonUnauthorized
	}
	return id, nil
}

func (ws *WebSocket) TextMessageHandler() websocket.TextMessageHandler {
	return ws.textMessageHandler
}

func (ws *WebSocket) BinaryMessageHandler() websocket.BinaryMessageHandler {
	return ws.binaryMessageHandler
}

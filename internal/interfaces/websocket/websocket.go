package websocket

import (
	"context"
	"net/http"
	"strings"

	"github.com/goairix/app/internal/application/passport/dto/command"
	sharedErrors "github.com/goairix/app/internal/domain/shared/errors"
)

// TokenVerifier provides the handshake's only application operation.
type TokenVerifier interface {
	VerifyToken(context.Context, *command.VerifyTokenCommand) (map[string]any, error)
}

// WebSocket authenticates upgrade requests.
type WebSocket struct{ passport TokenVerifier }

// NewWebSocket binds the account verifier without constructing login dependencies.
func NewWebSocket(passport TokenVerifier) *WebSocket { return &WebSocket{passport: passport} }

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

	user, err := ws.passport.VerifyToken(r.Context(), &command.VerifyTokenCommand{
		UserType: "user",
		Token:    token,
	})
	if err != nil {
		return "", err
	}
	id, ok := user["user_id"].(string)
	if !ok || id == "" {
		return "", sharedErrors.ErrCommonUnauthorized
	}
	return id, nil
}

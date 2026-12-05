package websocket

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/goairix/app/internal/application/passport/dto/command"
	"github.com/goairix/app/internal/application/passport/service"
	ws "github.com/goairix/app/internal/infrastructure/pkg/websocket"
)

type passportStub struct {
	service.PassportApplicationService
	verify func(context.Context, *command.VerifyTokenCommand) (map[string]any, error)
}

func (s passportStub) VerifyToken(ctx context.Context, cmd *command.VerifyTokenCommand) (map[string]any, error) {
	return s.verify(ctx, cmd)
}

func TestAuthenticateUsesUserPassport(t *testing.T) {
	for _, tc := range []struct {
		name, query, header, want string
	}{
		{
			"bearer",
			"",
			"Bearer header-token",
			"header-token",
		},
		{
			"query",
			"?token=query-token",
			"",
			"query-token",
		},
		{
			"header takes precedence",
			"?token=query-token",
			"Bearer header-token",
			"header-token",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequestWithContext(
				t.Context(),
				http.MethodGet,
				"/ws/v1/message"+tc.query,
				nil,
			)
			if tc.header != "" {
				r.Header.Set("Authorization", tc.header)
			}
			const userID = "8d33a17f-df8b-4baa-ae4d-703875909786"
			socket := NewWebSocket(
				passportStub{
					verify: func(
						ctx context.Context,
						cmd *command.VerifyTokenCommand,
					) (map[string]any, error) {
						if ctx != r.Context() ||
							cmd.UserType != "user" ||
							cmd.Token != tc.want {
							t.Fatalf("unexpected verification command or context")
						}
						return map[string]any{"user_id": userID}, nil
					},
				},
			)
			if id, err := socket.Authenticate(r); id != userID || err != nil {
				t.Fatalf("Authenticate returned %q, %v", id, err)
			}
		})
	}
}

func TestHandshakeRejectsUnauthorizedBeforeUpgrade(t *testing.T) {
	for _, tc := range []struct {
		name, query, header string
		wantVerification    bool
		user                map[string]any
		err                 error
	}{
		{name: "missing credential"},
		{
			name:   "malformed header takes precedence",
			query:  "?token=credential",
			header: "Basic credential",
		},
		{
			name:             "verification failed",
			query:            "?token=credential",
			wantVerification: true,
			err:              errors.New("private verification detail"),
		},
		{
			name:             "missing identity",
			header:           "Bearer credential",
			wantVerification: true,
		},
		{
			name:             "empty identity",
			header:           "Bearer credential",
			wantVerification: true,
			user:             map[string]any{"user_id": ""},
		},
		{
			name:             "invalid identity type",
			header:           "Bearer credential",
			wantVerification: true,
			user:             map[string]any{"user_id": 42},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			verified := false
			socket := NewWebSocket(
				passportStub{
					verify: func(
						context.Context,
						*command.VerifyTokenCommand,
					) (map[string]any, error) {
						verified = true
						return tc.user, tc.err
					},
				},
			)
			r := httptest.NewRequest(http.MethodGet, "/ws/v1/message"+tc.query, nil)
			if tc.header != "" {
				r.Header.Set("Authorization", tc.header)
			}
			r.Header.Set("Connection", "Upgrade")
			r.Header.Set("Upgrade", "websocket")
			res := httptest.NewRecorder()
			ws.NewHub(nil).Serve(res, r, socket.Authenticate, nil)
			if verified != tc.wantVerification || res.Code != http.StatusUnauthorized ||
				res.Body.String() != "Unauthorized\n" {
				t.Fatalf(
					"verified=%v status=%d body=%q",
					verified,
					res.Code,
					res.Body.String(),
				)
			}
		})
	}
}

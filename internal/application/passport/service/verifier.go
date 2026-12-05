package service

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/google/uuid"

	"github.com/goairix/app/internal/application/passport/dto/command"
	passportErrors "github.com/goairix/app/internal/domain/passport/errors"
	"github.com/goairix/app/internal/domain/passport/valueobject"
	permissionRepository "github.com/goairix/app/internal/domain/permission/repository"
	sharedErrors "github.com/goairix/app/internal/domain/shared/errors"
	userErrors "github.com/goairix/app/internal/domain/user/errors"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/trace"
	"github.com/goairix/app/internal/infrastructure/pkg/token"
)

// AccountStatusReader reads current account status for token verification.
type AccountStatusReader interface {
	IsEnabled(context.Context, uuid.UUID) (bool, error)
}

// TokenVerifier verifies token purpose, identity and current account status for authenticated requests.
type TokenVerifier struct {
	users           AccountStatusReader
	adminRepository permissionRepository.AdminRepository
}

// NewTokenVerifier assembles the shared verification rules for HTTP and WebSocket callers.
func NewTokenVerifier(users AccountStatusReader, admins permissionRepository.AdminRepository) *TokenVerifier {
	return &TokenVerifier{
		users:           users,
		adminRepository: admins,
	}
}

// VerifyToken checks the business token and returns its authenticated identity.
func (svc *TokenVerifier) VerifyToken(ctx context.Context, cmd *command.VerifyTokenCommand) (map[string]any, error) {
	spanCtx, span := trace.Tracer().Start(ctx, passportTraceSpanName+".VerifyToken")
	defer span.End()

	if cmd == nil {
		return nil, passportErrors.ErrTokenInvalid
	}
	_, identity, err := svc.verifiedIdentity(spanCtx, cmd.Token, cmd.UserType, false)
	return identity, err
}

// verifiedIdentity 同时校验令牌用途、身份和当前账号状态，供业务鉴权与刷新复用。
func (svc *TokenVerifier) verifiedIdentity(
	ctx context.Context,
	raw string,
	expectedUserType string,
	refresh bool,
) (string, map[string]any, error) {
	claims, err := token.VerifyToken(raw)
	if err != nil {
		return "", nil, passportErrors.ErrTokenInvalid.WrapNew(err)
	}
	purpose, ok := claims["is_refresh_token"].(bool)
	if !ok {
		return "", nil, passportErrors.ErrTokenInvalid
	}
	if purpose != refresh {
		if refresh {
			return "", nil, passportErrors.ErrBizTokenCannotUsedForRefreshToken
		}
		return "", nil, passportErrors.ErrRefreshTokenCannotUsedForBizToken
	}

	userType, _ := claims["user_type"].(string)
	if !refresh && userType != expectedUserType {
		return "", nil, sharedErrors.ErrCommonUnauthorized
	}
	switch userType {
	case "user":
		id, _ := claims["user_id"].(string)
		uid, err := uuid.Parse(id)
		if err != nil || uid == uuid.Nil {
			return "", nil, passportErrors.ErrTokenInvalid
		}
		platform, _ := claims["platform_type"].(string)
		if platform != valueobject.PlatformWxMinioProgram.String() &&
			platform != valueobject.PlatformWxOfficial.String() {
			return "", nil, passportErrors.ErrTokenInvalid
		}
		if err := svc.requireEnabledUser(ctx, uid); err != nil {
			return "", nil, err
		}
		return userType, map[string]any{"user_id": uid.String(), "platform_type": platform}, nil
	case "ams":
		// 已签发的 JWT 以 JSON 数字保存 uint64，必须在转换为浮点数前读取原文。
		number, _ := claims["admin_id"].(json.Number)
		id, err := strconv.ParseUint(number.String(), 10, 64)
		if err != nil || id == 0 {
			return "", nil, passportErrors.ErrTokenInvalid
		}
		admin, err := svc.adminRepository.FindById(ctx, id)
		if err != nil {
			return "", nil, passportErrors.ErrAdminUsernameQueryFailed.WrapNew(err)
		}
		if admin == nil || admin.ID != id {
			return "", nil, sharedErrors.ErrCommonUnauthorized
		}
		if err := admin.RequireEnabled(); err != nil {
			return "", nil, err
		}
		return userType, map[string]any{"admin_id": id}, nil
	default:
		return "", nil, sharedErrors.ErrCommonUnauthorized
	}
}

// requireEnabledUser 从持久化状态判断登录资格，避免使用缓存中的旧状态。
func (svc *TokenVerifier) requireEnabledUser(ctx context.Context, id uuid.UUID) error {
	enabled, err := svc.users.IsEnabled(ctx, id)
	if err != nil {
		return userErrors.ErrUserQueryFailed.WrapNew(err)
	}
	if !enabled {
		return userErrors.ErrUserDisabled
	}
	return nil
}

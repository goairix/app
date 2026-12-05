package service

import (
	"context"

	"github.com/google/uuid"

	"github.com/goairix/app/internal/application/passport/dto/command"
	"github.com/goairix/app/internal/application/passport/dto/response"
	passportErrors "github.com/goairix/app/internal/domain/passport/errors"
	"github.com/goairix/app/internal/domain/passport/model"
	"github.com/goairix/app/internal/domain/passport/valueobject"
	permissionRepository "github.com/goairix/app/internal/domain/permission/repository"
	sharedErrors "github.com/goairix/app/internal/domain/shared/errors"
	sharedVO "github.com/goairix/app/internal/domain/shared/valueobject"
	userErrors "github.com/goairix/app/internal/domain/user/errors"
	userModel "github.com/goairix/app/internal/domain/user/model"
	userRepository "github.com/goairix/app/internal/domain/user/repository"
	"github.com/goairix/app/internal/domain/user/service"
	userVO "github.com/goairix/app/internal/domain/user/valueobject"
	"github.com/goairix/app/internal/infrastructure/pkg/logger"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/trace"
	"github.com/goairix/app/internal/infrastructure/pkg/token"
)

// PassportApplicationService 认证应用服务
type PassportApplicationService interface {
	Login(ctx context.Context, cmd *command.LoginCommand) (*response.LoginResponse, error)
	RefreshToken(ctx context.Context, refreshToken string) (*response.LoginResponse, error)
	VerifyToken(ctx context.Context, cmd *command.VerifyTokenCommand) (map[string]any, error)
}

// AvatarURLResolver 为登录响应用当前请求的上下文解析头像访问地址。
type AvatarURLResolver interface {
	PublicURL(ctx context.Context, avatar userVO.Avatar) string
}

// WeChatLogin resolves the identity and phone number verified by the mini program.
type WeChatLogin interface {
	IDsByCode(ctx context.Context, code string) (openID, unionID string, err error)
	PhoneNumber(ctx context.Context, code, openID string) (string, error)
}

const passportTraceSpanName = "application.passport.service.PassportApplicationService"

type passportApplicationService struct {
	*TokenVerifier
	wechat            WeChatLogin
	userRepository    userRepository.UserRepository
	userDomainService service.UserDomainService
	adminRepository   permissionRepository.AdminRepository
	avatarURLs        AvatarURLResolver
}

func NewPassportApplicationService(
	userRepository userRepository.UserRepository,
	userDomainService service.UserDomainService,
	adminRepository permissionRepository.AdminRepository,
	avatarURLs AvatarURLResolver,
	wechat WeChatLogin,
) PassportApplicationService {
	return &passportApplicationService{
		TokenVerifier:     NewTokenVerifier(userRepository, adminRepository),
		wechat:            wechat,
		userRepository:    userRepository,
		userDomainService: userDomainService,
		adminRepository:   adminRepository,
		avatarURLs:        avatarURLs,
	}
}

func (svc *passportApplicationService) Login(
	ctx context.Context,
	cmd *command.LoginCommand,
) (*response.LoginResponse, error) {
	spanCtx, span := trace.Tracer().Start(ctx, passportTraceSpanName+".Login")
	defer span.End()

	if cmd == nil {
		return nil, passportErrors.ErrLoginFailed
	}

	var data map[string]any
	var attach map[string]any

	switch cmd.UserType {
	case "user": // 用户登录
		info, err := svc.userLogin(spanCtx, cmd)
		if err != nil {
			return nil, err
		}
		if info == nil {
			return nil, passportErrors.ErrLoginFailed
		}
		if !info.Registered {
			return &response.LoginResponse{Registered: false}, nil
		}

		data = map[string]any{
			"user_id":       info.UserId.String(),
			"platform_type": info.PlatformType.String(),
		}
		attach = map[string]any{
			"nickname": info.Telephone,
			"avatar":   info.Avatar,
		}

	case "ams": // 管理员登录
		info, err := svc.amsLogin(spanCtx, cmd)
		if err != nil {
			return nil, err
		}
		if info == nil {
			return nil, passportErrors.ErrLoginFailed
		}

		data = map[string]any{
			"admin_id": info.AdminID,
		}
		attach = map[string]any{
			"username":    info.Username,
			"is_super":    info.IsSuper,
			"permissions": info.Permissions,
		}

	default:
		return nil, passportErrors.ErrLoginUserTypeInvalid
	}

	tokenClaims, err := token.GenerateToken(cmd.UserType, data, attach)
	if err != nil {
		return nil, err
	}

	return &response.LoginResponse{
		Registered:         tokenClaims.Registered,
		Token:              tokenClaims.Token,
		Expire:             tokenClaims.Expire,
		RefreshToken:       tokenClaims.RefreshToken,
		RefreshTokenExpire: tokenClaims.RefreshTokenExpire,
		Attach:             tokenClaims.Attach,
	}, nil
}

func (svc *passportApplicationService) RefreshToken(
	ctx context.Context,
	refreshToken string,
) (*response.LoginResponse, error) {
	spanCtx, span := trace.Tracer().Start(ctx, passportTraceSpanName+".RefreshToken")
	defer span.End()

	userType, data, err := svc.verifiedIdentity(spanCtx, refreshToken, "", true)
	if err != nil {
		return nil, err
	}

	tokenClaims, err := token.GenerateToken(userType, data, nil)
	if err != nil {
		logger.Error(spanCtx, "token生成失败", logger.ErrorField(err))
		return nil, err
	}

	return &response.LoginResponse{
		Registered:         tokenClaims.Registered,
		Token:              tokenClaims.Token,
		Expire:             tokenClaims.Expire,
		RefreshToken:       tokenClaims.RefreshToken,
		RefreshTokenExpire: tokenClaims.RefreshTokenExpire,
		Attach:             tokenClaims.Attach,
	}, nil
}

func (svc *passportApplicationService) userLogin(
	ctx context.Context,
	cmd *command.LoginCommand,
) (*model.UserLoginInfo, error) {
	if cmd.GrantType != "wx_code" && cmd.GrantType != "wx_telephone" {
		return nil, passportErrors.ErrPassportUserGrantTypeInvalid
	}
	if cmd.WxCode == "" {
		return nil, passportErrors.ErrPassportGetWxUserFailed
	}
	openID, unionID, err := svc.wechat.IDsByCode(ctx, cmd.WxCode)
	if err != nil {
		logger.Error(
			ctx,
			passportErrors.ErrPassportGetWxUserFailed.Message,
			logger.ErrorField(err),
		)
		return nil, passportErrors.ErrPassportGetWxUserFailed.WrapNew(err)
	}
	if openID == "" {
		return nil, passportErrors.ErrPassportGetWxUserFailed
	}

	var telephone string
	if cmd.GrantType == "wx_telephone" {
		telephone, err = svc.wechat.PhoneNumber(ctx, cmd.Code, openID)
		if err != nil {
			return nil, passportErrors.ErrPassportGetWxUserFailed.WrapNew(err)
		}
		if telephone == "" {
			return nil, userErrors.ErrUserWxTelephoneParsingFailed
		}
	}
	return svc.loginWithWeChatIdentity(ctx, openID, unionID, telephone)
}

// loginWithWeChatIdentity 仅接受通过微信服务端校验的标识和手机号。
func (svc *passportApplicationService) loginWithWeChatIdentity(
	ctx context.Context,
	openID string,
	unionID string,
	telephone string,
) (*model.UserLoginInfo, error) {
	var user *userModel.User
	var err error
	if telephone != "" {
		user, err = svc.userDomainService.FindByTelephone(ctx, telephone)
	} else {
		if unionID != "" {
			user, err = svc.userDomainService.FindByWxUnionId(ctx, unionID)
		}
		if err == nil && (user == nil || user.ID == uuid.Nil) {
			user, err = svc.userDomainService.FindByOpenId(
				ctx,
				valueobject.PlatformWxMinioProgram.String(),
				openID,
			)
		}
	}
	if err != nil {
		return nil, passportErrors.ErrPassportGetWxUserFailed.WrapNew(err)
	}
	if user == nil || user.ID == uuid.Nil {
		if telephone == "" {
			return &model.UserLoginInfo{Registered: false}, nil
		}
		user, err = svc.userDomainService.Create(
			ctx,
			telephone,
			unionID,
			openID,
			"",
			"",
		)
		if err != nil {
			return nil, err
		}
		if err = svc.userRepository.Create(ctx, user); err != nil {
			return nil, userErrors.ErrUserRegisterFailed.WrapNew(err)
		}
	} else {
		if !user.Status.Bool() {
			return nil, userErrors.ErrUserDisabled
		}
		if telephone != "" {
			binding, err := user.WeChatBindingForLogin(openID, unionID)
			if err != nil {
				return nil, err
			}
			if err := svc.userRepository.UpdateWeChatBinding(ctx, binding); err != nil {
				return nil, userErrors.ErrUserAuthFailed.WrapNew(err)
			}
		}
	}

	return &model.UserLoginInfo{
		Registered:   true,
		PlatformType: valueobject.PlatformWxMinioProgram,
		UserId:       user.ID,
		Telephone:    user.Telephone.Value(),
		Avatar:       svc.avatarURLs.PublicURL(ctx, user.Avatar),
	}, nil
}

func (svc *passportApplicationService) amsLogin(
	ctx context.Context,
	cmd *command.LoginCommand,
) (*model.AdminLoginInfo, error) {
	username, err := sharedVO.NewUsername(cmd.Username)
	if err != nil {
		return nil, err
	}
	if len(cmd.Password) == 0 {
		return nil, sharedErrors.ErrSharedPasswordEmpty
	}

	admin, err := svc.adminRepository.FindByUsername(ctx, username)
	if err != nil {
		logger.Error(
			ctx,
			passportErrors.ErrAdminUsernameQueryFailed.Message,
			logger.ErrorField(err),
		)
		return nil, passportErrors.ErrAdminUsernameQueryFailed.WrapNew(err)
	}
	if admin == nil || admin.ID <= 0 {
		return nil, passportErrors.ErrAdminUsernameNotFound
	}

	if !admin.SafePassword.Verify(cmd.Password) {
		return nil, passportErrors.ErrAdminPasswordInvalid
	}

	if err := admin.RequireEnabled(); err != nil {
		return nil, err
	}

	return &model.AdminLoginInfo{
		AdminID:     admin.ID,
		Username:    admin.Username.Value(),
		IsSuper:     admin.IsSuper.Bool(),
		Permissions: []string{},
	}, nil
}

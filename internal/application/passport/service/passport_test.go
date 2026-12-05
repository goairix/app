package service

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/goairix/app/internal/application/passport/dto/command"
	passportErrors "github.com/goairix/app/internal/domain/passport/errors"
	"github.com/goairix/app/internal/domain/passport/valueobject"
	permissionErrors "github.com/goairix/app/internal/domain/permission/errors"
	permissionModel "github.com/goairix/app/internal/domain/permission/model"
	permissionRepository "github.com/goairix/app/internal/domain/permission/repository"
	sharedVO "github.com/goairix/app/internal/domain/shared/valueobject"
	userErrors "github.com/goairix/app/internal/domain/user/errors"
	userModel "github.com/goairix/app/internal/domain/user/model"
	userRepository "github.com/goairix/app/internal/domain/user/repository"
	userService "github.com/goairix/app/internal/domain/user/service"
	userVO "github.com/goairix/app/internal/domain/user/valueobject"
	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/token"
)

type loginAdmins struct {
	permissionRepository.AdminRepository
	admin *permissionModel.Admin
}

func (r *loginAdmins) FindById(_ context.Context, id uint64) (*permissionModel.Admin, error) {
	if r.admin == nil || r.admin.ID != id {
		return nil, nil
	}
	return r.admin, nil
}

func (r *loginAdmins) FindByUsername(_ context.Context, username sharedVO.Username) (*permissionModel.Admin, error) {
	if r.admin == nil || r.admin.Username != username {
		return nil, nil
	}
	return r.admin, nil
}

func configureTokens(t *testing.T) {
	t.Helper()
	previous := config.Current()
	cfg := &config.Config{}
	cfg.Security.JWT.Secret = "unit-test-only"
	config.Publish(cfg)
	t.Cleanup(func() { config.Publish(previous) })
}

func TestAdminTokenLifecycle(t *testing.T) {
	configureTokens(t)
	ctx := t.Context()
	username, err := sharedVO.NewUsername("operator")
	require.NoError(t, err)
	password, err := sharedVO.NewPassword("B7p!m2Qr")
	require.NoError(t, err)
	admin := &permissionModel.Admin{
		ID:           math.MaxUint64,
		Username:     username,
		SafePassword: password,
		Status:       sharedVO.BinaryStatusTrue,
	}
	repo := &loginAdmins{admin: admin}
	svc := NewPassportApplicationService(nil, nil, repo, nil, nil)
	login := &command.LoginCommand{
		UserType: "ams",
		Username: username.Value(),
		Password: "B7p!m2Qr",
	}
	first, err := svc.Login(ctx, login)
	require.NoError(t, err)
	biz := &command.VerifyTokenCommand{
		UserType: "ams",
		Token:    first.Token.(string),
	}
	refresh := first.RefreshToken.(string)
	identity, err := svc.VerifyToken(ctx, biz)
	require.NoError(t, err)
	require.Equal(t, admin.ID, identity["admin_id"])

	second, err := svc.RefreshToken(ctx, refresh)
	require.NoError(t, err)
	identity, err = svc.VerifyToken(ctx, &command.VerifyTokenCommand{
		UserType: "ams",
		Token:    second.Token.(string),
	})
	require.NoError(t, err)
	require.Equal(t, admin.ID, identity["admin_id"])
	_, err = svc.RefreshToken(ctx, second.RefreshToken.(string))
	require.NoError(t, err)

	_, err = svc.RefreshToken(ctx, biz.Token)
	require.ErrorIs(t, err, passportErrors.ErrBizTokenCannotUsedForRefreshToken)
	_, err = svc.VerifyToken(ctx, &command.VerifyTokenCommand{
		UserType: "ams",
		Token:    refresh,
	})
	require.ErrorIs(t, err, passportErrors.ErrRefreshTokenCannotUsedForBizToken)
	_, err = svc.VerifyToken(ctx, &command.VerifyTokenCommand{
		UserType: "user",
		Token:    biz.Token,
	})
	require.Error(t, err)

	admin.Status = sharedVO.BinaryStatusFalse
	_, err = svc.Login(ctx, login)
	require.ErrorIs(t, err, permissionErrors.ErrAdminDisabled)
	_, err = svc.VerifyToken(ctx, biz)
	require.ErrorIs(t, err, permissionErrors.ErrAdminDisabled)
	_, err = svc.RefreshToken(ctx, refresh)
	require.ErrorIs(t, err, permissionErrors.ErrAdminDisabled)

	repo.admin = nil
	_, err = svc.VerifyToken(ctx, biz)
	require.Error(t, err)
	_, err = svc.RefreshToken(ctx, refresh)
	require.Error(t, err)
}

type loginUsers struct {
	userRepository.UserRepository
	profile       *userModel.User
	enabled       bool
	created       *userModel.User
	bindingWrites int
	binding       *userModel.User
	writeErr      error
}

func (r *loginUsers) IsEnabled(_ context.Context, id uuid.UUID) (bool, error) {
	return r.profile != nil && r.profile.ID == id && r.enabled, nil
}

func (r *loginUsers) FindByUnionId(context.Context, string) (*userModel.User, error) {
	return nil, nil
}

func (r *loginUsers) FindByOpenId(context.Context, string, string) (*userModel.User, error) {
	return r.profile, nil
}

func (r *loginUsers) FindByTelephone(context.Context, string) (*userModel.User, error) {
	return r.profile, nil
}

func (r *loginUsers) Create(_ context.Context, user *userModel.User) error {
	r.created = user
	return r.writeErr
}

func (r *loginUsers) UpdateWeChatBinding(_ context.Context, binding *userModel.User) error {
	r.binding = binding
	r.bindingWrites++
	return r.writeErr
}

type loginAvatar struct{}

func (loginAvatar) PublicURL(_ context.Context, avatar userVO.Avatar) string {
	return "https://cdn.example/" + avatar.Value()
}

func TestVerifiedWeChatLogin(t *testing.T) {
	ctx := t.Context()
	openID, err := userVO.NewWxMiniProgramOpenID("test-identity")
	require.NoError(t, err)
	phone, err := sharedVO.NewTelephone("13800138000")
	require.NoError(t, err)
	avatar, err := userVO.NewAvatar("portraits/u.png")
	require.NoError(t, err)
	profile := &userModel.User{
		ID:                  uuid.New(),
		Status:              sharedVO.BinaryStatusFalse,
		WxMiniProgramOpenID: openID,
		Telephone:           phone,
		Avatar:              avatar,
	}
	repo := &loginUsers{profile: profile}
	svc := &passportApplicationService{
		userRepository:    repo,
		userDomainService: userService.NewUserDomainService(repo),
		avatarURLs:        loginAvatar{},
	}
	_, err = svc.Login(ctx, &command.LoginCommand{
		UserType:  "user",
		GrantType: "openid",
	})
	require.ErrorIs(t, err, passportErrors.ErrPassportUserGrantTypeInvalid)

	for _, telephone := range []string{"", phone.Value()} {
		info, err := svc.loginWithWeChatIdentity(
			ctx,
			openID.Value(),
			"verified-union-id",
			telephone,
		)
		require.ErrorIs(t, err, userErrors.ErrUserDisabled)
		require.Nil(t, info)
	}
	require.Zero(t, repo.bindingWrites)
	require.Empty(t, profile.WxUnionID.Value())

	profile.Status = sharedVO.BinaryStatusTrue
	for _, telephone := range []string{"", phone.Value()} {
		info, err := svc.loginWithWeChatIdentity(
			ctx,
			openID.Value(),
			"verified-union-id",
			telephone,
		)
		require.NoError(t, err)
		require.True(t, info.Registered)
		require.Equal(t, profile.ID, info.UserId)
		require.Equal(t, "https://cdn.example/portraits/u.png", info.Avatar)
	}
	require.Equal(t, 1, repo.bindingWrites)
	require.Equal(t, "verified-union-id", repo.binding.WxUnionID.Value())
	profile.WxUnionID = repo.binding.WxUnionID

	info, err := svc.loginWithWeChatIdentity(ctx, "different", "", phone.Value())
	require.ErrorIs(t, err, userErrors.ErrUserTelephoneBound)
	require.Nil(t, info)
	require.Equal(t, 1, repo.bindingWrites)

	repo.writeErr = errors.New("write failed")
	info, err = svc.loginWithWeChatIdentity(ctx, openID.Value(), "", phone.Value())
	require.ErrorIs(t, err, repo.writeErr)
	require.Nil(t, info)

	require.Empty(t, repo.binding.WxUnionID.Value())
	require.Equal(t, "verified-union-id", profile.WxUnionID.Value())

	repo.profile = nil
	info, err = svc.loginWithWeChatIdentity(ctx, openID.Value(), "", "")
	require.NoError(t, err)
	require.False(t, info.Registered)
	info, err = svc.loginWithWeChatIdentity(ctx, openID.Value(), "", phone.Value())
	require.ErrorIs(t, err, repo.writeErr)
	require.Nil(t, info)

	repo.writeErr = nil
	info, err = svc.loginWithWeChatIdentity(ctx, openID.Value(), "", phone.Value())
	require.NoError(t, err)
	require.True(t, info.Registered)
	require.Equal(t, repo.created.ID, info.UserId)
	require.True(t, repo.created.Status.Bool())
}

func TestUserTokenChecksCurrentStatus(t *testing.T) {
	configureTokens(t)
	user := &userModel.User{ID: uuid.New()}
	repo := &loginUsers{
		profile: user,
		enabled: true,
	}
	svc := NewPassportApplicationService(repo, nil, nil, nil, nil)
	data := map[string]any{
		"user_id":       user.ID.String(),
		"platform_type": valueobject.PlatformWxMinioProgram.String(),
	}
	tokens, err := token.GenerateToken("user", data, nil)
	require.NoError(t, err)
	cmd := &command.VerifyTokenCommand{
		UserType: "user",
		Token:    tokens.Token.(string),
	}
	identity, err := svc.VerifyToken(t.Context(), cmd)
	require.NoError(t, err)
	require.Equal(t, data, identity)
	_, err = svc.RefreshToken(t.Context(), tokens.RefreshToken.(string))
	require.NoError(t, err)
	repo.enabled = false
	_, err = svc.VerifyToken(t.Context(), cmd)
	require.ErrorIs(t, err, userErrors.ErrUserDisabled)
	_, err = svc.RefreshToken(t.Context(), tokens.RefreshToken.(string))
	require.ErrorIs(t, err, userErrors.ErrUserDisabled)
}

func TestInvalidTokenClaimsAreRejected(t *testing.T) {
	configureTokens(t)
	svc := NewPassportApplicationService(nil, nil, nil, nil, nil)
	for _, tc := range []struct {
		userType string
		data     map[string]any
	}{
		{
			"ams",
			nil,
		},
		{
			"ams",
			map[string]any{"admin_id": 0},
		},
		{
			"ams",
			map[string]any{"admin_id": 1, "is_refresh_token": nil},
		},
		{
			"ams",
			map[string]any{"admin_id": 1, "is_refresh_token": "false"},
		},
		{
			"user",
			map[string]any{
				"platform_type": valueobject.PlatformWxMinioProgram.String(),
				"user_id":       uuid.Nil.String(),
			},
		},
		{
			"user",
			map[string]any{"user_id": uuid.NewString()},
		},
	} {
		tokens, err := token.GenerateToken(tc.userType, tc.data, nil)
		require.NoError(t, err)
		_, err = svc.VerifyToken(t.Context(), &command.VerifyTokenCommand{
			UserType: tc.userType,
			Token:    tokens.Token.(string),
		})
		require.ErrorIs(t, err, passportErrors.ErrTokenInvalid)
		_, err = svc.RefreshToken(t.Context(), tokens.RefreshToken.(string))
		require.ErrorIs(t, err, passportErrors.ErrTokenInvalid)
	}
}

func TestHandshakeVerifierUsesAccountStatus(t *testing.T) {
	configureTokens(t)
	user := &userModel.User{ID: uuid.New()}
	repo := &loginUsers{
		profile: user,
		enabled: true,
	}
	verifier := NewTokenVerifier(repo, nil)
	tokens, err := token.GenerateToken(
		"user",
		map[string]any{
			"user_id":       user.ID.String(),
			"platform_type": valueobject.PlatformWxMinioProgram.String(),
		},
		nil,
	)
	require.NoError(t, err)
	cmd := &command.VerifyTokenCommand{
		UserType: "user",
		Token:    tokens.Token.(string),
	}
	identity, err := verifier.VerifyToken(t.Context(), cmd)
	require.NoError(t, err)
	require.Equal(t, user.ID.String(), identity["user_id"])
	repo.enabled = false
	_, err = verifier.VerifyToken(t.Context(), cmd)
	require.ErrorIs(t, err, userErrors.ErrUserDisabled)
}

type verifiedWeChat struct {
	code, phoneCode, phoneOpenID string
	phone                        string
}

func (w *verifiedWeChat) IDsByCode(_ context.Context, code string) (string, string, error) {
	w.code = code
	return "verified-open-id", "verified-union-id", nil
}

func (w *verifiedWeChat) PhoneNumber(_ context.Context, code, openID string) (string, error) {
	w.phoneCode, w.phoneOpenID = code, openID
	return w.phone, nil
}

func TestLoginUsesVerifiedPhoneAndIdentity(t *testing.T) {
	configureTokens(t)
	users := &loginUsers{}
	wx := &verifiedWeChat{}
	svc := NewPassportApplicationService(
		users,
		userService.NewUserDomainService(users),
		nil,
		loginAvatar{},
		wx,
	)
	cmd := &command.LoginCommand{
		UserType:  "user",
		GrantType: "wx_telephone",
		WxCode:    "login-code",
		Code:      "phone-code",
	}

	_, err := svc.Login(t.Context(), cmd)
	require.ErrorIs(t, err, userErrors.ErrUserWxTelephoneParsingFailed)
	require.Nil(t, users.created)
	wx.phone = "13800138000"
	login, err := svc.Login(t.Context(), cmd)
	require.NoError(t, err)
	require.True(t, login.Registered)
	require.Equal(t, "login-code", wx.code)
	require.Equal(t, "phone-code", wx.phoneCode)
	require.Equal(t, "verified-open-id", wx.phoneOpenID)
	require.Equal(t, wx.phone, users.created.Telephone.Value())
	require.Equal(
		t,
		"verified-open-id",
		users.created.WxMiniProgramOpenID.Value(),
	)
	require.Equal(t, "verified-union-id", users.created.WxUnionID.Value())
}

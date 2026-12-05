package wx

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/goairix/wx/v2/miniapp"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/goairix/app/internal/infrastructure/config"
	wxCache "github.com/goairix/app/internal/infrastructure/pkg/wx/cache"
)

// Login 复用微信 SDK 客户端，登录会话始终使用启动时选择的 Redis 和键前缀。
type Login struct {
	client            redis.UniversalClient
	keyPrefix         string
	sdk               *miniapp.Client
	miniProgramConfig miniapp.Config
	miniProgramMu     sync.Mutex
}

// NewLogin 为微信换码和手机号查询绑定缓存，SDK 凭据在请求时读取。
func NewLogin(client redis.UniversalClient, keyPrefix string) *Login {
	return &Login{client: client, keyPrefix: keyPrefix}
}

// miniProgram 返回微信小程序 SDK 客户端。
func (l *Login) miniProgram() (*miniapp.Client, error) {
	cfg := config.Current()
	if cfg == nil {
		return nil, fmt.Errorf("wx miniapp: config is not loaded")
	}
	requested := miniapp.Config{
		AppID:     cfg.ThirdParty.Wx.MiniProgram.AppId,
		AppSecret: cfg.ThirdParty.Wx.MiniProgram.Secret,
	}

	l.miniProgramMu.Lock()
	defer l.miniProgramMu.Unlock()
	if l.sdk != nil && l.miniProgramConfig == requested {
		return l.sdk, nil
	}
	client, err := miniapp.NewClient(
		requested,
		miniapp.WithCache(wxCache.NewRedis(l.client)),
	)
	if err != nil {
		return nil, err
	}
	l.sdk = client
	l.miniProgramConfig = requested
	return client, nil
}

// IDsByCode 根据 wx.login 的 code 获取 OpenID 和 UnionID。
func (l *Login) IDsByCode(ctx context.Context, code string) (openID, unionID string, err error) {
	cacheKey := "user:wx:login:code:" + code
	if l.keyPrefix != "" {
		cacheKey = l.keyPrefix + ":" + cacheKey
	}

	if l.client.Exists(ctx, cacheKey).Val() > 0 {
		cacheSessionKey := l.client.Get(ctx, cacheKey).Val()
		sessionCacheKey := "wx:mini_program_session_key:" + cacheSessionKey
		session := l.client.HGetAll(ctx, sessionCacheKey).Val()
		return session["openid"], session["union_id"], nil
	}

	miniApp, clientErr := l.miniProgram()
	if clientErr != nil {
		return "", "", clientErr
	}
	session, sessionErr := miniApp.Auth().Code2Session(ctx, code)
	if sessionErr != nil {
		return "", "", sessionErr
	}

	cacheSessionKey := uuid.NewString()
	sessionCacheKey := "wx:mini_program_session_key:" + cacheSessionKey

	l.client.HMSet(ctx, sessionCacheKey, map[string]string{
		"session_key": session.SessionKey,
		"openid":      session.OpenID,
		"union_id":    session.UnionID,
	})
	l.client.Expire(ctx, sessionCacheKey, 30*time.Minute)
	l.client.Set(ctx, cacheKey, cacheSessionKey, 30*time.Minute)

	return session.OpenID, session.UnionID, nil
}

// PhoneNumber uses the open ID verified for the same login to redeem a phone-number code.
func (l *Login) PhoneNumber(ctx context.Context, code, openID string) (string, error) {
	client, err := l.miniProgram()
	if err != nil {
		return "", err
	}
	phone, err := client.Users().GetPhoneNumber(ctx, code, openID)
	if err != nil || phone == nil {
		return "", err
	}
	return phone.PurePhoneNumber, nil
}

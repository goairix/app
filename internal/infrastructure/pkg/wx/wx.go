package wx

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	wxredis "github.com/goairix/wx/core/cache/redis"
	"github.com/goairix/wx/v2/miniapp"
	"github.com/goairix/wx/v2/miniapp/auth"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/logger"
)

var sharedWxHTTPClient = func() *http.Client {
	var transport *http.Transport
	if dt, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = dt.Clone()
	} else {
		transport = &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			ForceAttemptHTTP2:     true,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: time.Second,
		}
	}
	transport.MaxIdleConns = 100
	transport.MaxIdleConnsPerHost = 32
	transport.IdleConnTimeout = 90 * time.Second
	return &http.Client{
		Transport: transport,
		Timeout:   30 * time.Second,
	}
}()

// Login 复用微信 SDK 客户端，登录会话始终使用启动时选择的 Redis 和键前缀。
type Login struct {
	client            redis.UniversalClient
	keyPrefix         string
	sdk               *miniapp.Client
	miniProgramConfig miniapp.Config
	miniProgramMu     sync.RWMutex
}

// NewLogin 为微信换码和手机号查询绑定缓存，SDK 凭据在请求时读取。
func NewLogin(client redis.UniversalClient, keyPrefix string) *Login {
	return &Login{
		client:    client,
		keyPrefix: keyPrefix,
	}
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

	l.miniProgramMu.RLock()
	if l.sdk != nil && l.miniProgramConfig == requested {
		sdk := l.sdk
		l.miniProgramMu.RUnlock()
		return sdk, nil
	}
	l.miniProgramMu.RUnlock()

	l.miniProgramMu.Lock()
	defer l.miniProgramMu.Unlock()
	if l.sdk != nil && l.miniProgramConfig == requested {
		return l.sdk, nil
	}
	client, err := miniapp.NewClient(
		requested,
		miniapp.WithCache(wxredis.New(l.client)),
		miniapp.WithHTTPClient(sharedWxHTTPClient),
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

	if sessionID, err := l.client.Get(ctx, cacheKey).Result(); err == nil {
		session, err := l.client.HGetAll(ctx, "wx:mini_program_session_key:"+sessionID).Result()
		if err == nil && session["openid"] != "" {
			return session["openid"], session["union_id"], nil
		}
	}

	miniApp, clientErr := l.miniProgram()
	if clientErr != nil {
		return "", "", clientErr
	}
	session, sessionErr := miniApp.Auth().Code2Session(ctx, code)
	if sessionErr != nil {
		return "", "", sessionErr
	}

	if err := l.cacheSession(ctx, cacheKey, session); err != nil {
		// 换码已成功，缓存写入失败时仍交付本次已验证的身份。
		logger.Warn(
			ctx,
			"微信登录会话缓存写入失败",
			logger.ErrorField(err),
		)
	}
	return session.OpenID, session.UnionID, nil
}

// cacheSession 在同一 Redis 事务中写入会话哈希和有效期，兼容仍在运行的旧实例。
func (l *Login) cacheSession(ctx context.Context, cacheKey string, session *auth.Session) error {
	const ttl = 30 * time.Minute
	id := uuid.NewString()
	key := "wx:mini_program_session_key:" + id
	_, err := l.client.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.HSet(
			ctx,
			key,
			"session_key",
			session.SessionKey,
			"openid",
			session.OpenID,
			"union_id",
			session.UnionID,
		)
		p.Expire(ctx, key, ttl)
		return nil
	})
	if err != nil {
		return err
	}
	// 登录码和会话哈希可能在不同的集群槽，哈希提交后再发布具有独立有效期的索引。
	return l.client.Set(ctx, cacheKey, id, ttl).Err()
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

package aliyun

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/aliyun/alibaba-cloud-sdk-go/sdk"
	"github.com/aliyun/alibaba-cloud-sdk-go/sdk/auth/credentials"
	"github.com/aliyun/alibaba-cloud-sdk-go/sdk/requests"
	"github.com/bytedance/sonic"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/cache"
)

// Service holds the startup credentials, endpoints and token cache for Aliyun.
// Empty endpoints select the SDK's Shanghai recognition and token services.
type Service struct {
	Config         *config.Config
	Tokens         cache.Cache
	TokenURL       *url.URL
	RecognitionURL string

	mu      sync.Mutex
	refresh *tokenRefresh // Shared only by sessions using this service's credentials and cache.
}

// tokenRefresh owns the provider request until it finishes or every waiting session leaves.
type tokenRefresh struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	result  *TokenResult
	err     error
}

type TokenResult struct {
	ErrMsg string `json:"ErrMsg"`
	Token  Token  `json:"Token"`
}

type Token struct {
	UserId     string `json:"UserId"`
	Id         string `json:"Id"`
	ExpireTime int64  `json:"ExpireTime"`
}

const IsiTokenCacheKey = "aliyun_isi_token"

// requestTransport propagates refresh cancellation through the SDK, whose request
// does not accept a context. Each SDK client issues one token request.
type requestTransport struct{ ctx context.Context }

func (t requestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return http.DefaultTransport.RoundTrip(req.WithContext(t.ctx))
}

func (s *Service) cachedToken(ctx context.Context) *TokenResult {
	if data, err := s.Tokens.Get(ctx, IsiTokenCacheKey); err == nil {
		var token Token
		if sonic.Unmarshal([]byte(data), &token) == nil && token.Id != "" &&
			token.ExpireTime > time.Now().Unix() {
			return &TokenResult{Token: token}
		}
	}
	return nil
}

// GetToken shares one refresh across cache misses and lets each session cancel
// its own wait. The last departing session also cancels the provider request.
func (s *Service) GetToken(ctx context.Context) (*TokenResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if token := s.cachedToken(ctx); token != nil {
		return token, nil
	}

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s.mu.Lock()
		call := s.refresh
		switch {
		case call == nil:
			requestCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			call = &tokenRefresh{
				done:   make(chan struct{}),
				cancel: cancel,
			}
			s.refresh = call
			go s.refreshToken(requestCtx, call)
		case call.waiters == 0:
			// Finish the abandoned request before another refresh can write the cache.
			s.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-call.done:
				continue
			}
		}
		call.waiters++
		s.mu.Unlock()
		return s.waitForToken(ctx, call)
	}
}

func (s *Service) waitForToken(ctx context.Context, call *tokenRefresh) (*TokenResult, error) {
	select {
	case <-ctx.Done():
		s.mu.Lock()
		call.waiters--
		if call.waiters == 0 {
			call.cancel()
		}
		s.mu.Unlock()
		return nil, ctx.Err()
	case <-call.done:
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if call.err != nil {
			return nil, call.err
		}
		result := *call.result
		return &result, nil
	}
}

func (s *Service) refreshToken(ctx context.Context, call *tokenRefresh) {
	defer call.cancel()
	// A prior refresh may have filled the cache after this session's first lookup.
	call.result = s.cachedToken(ctx)
	if call.result == nil {
		call.result, call.err = s.requestToken(ctx)
	}
	s.mu.Lock()
	s.refresh = nil
	close(call.done)
	s.mu.Unlock()
}

func (s *Service) requestToken(ctx context.Context) (*TokenResult, error) {
	cfg := s.Config.ThirdParty.TTS.Provider.Aliyun
	opts := sdk.NewConfig()
	// The legacy SDK builds its HTTP request without the caller's context.
	opts.Transport = requestTransport{ctx: ctx}
	client, err := sdk.NewClientWithOptions(
		"cn-shanghai",
		opts,
		credentials.NewStaticAKCredentialsProvider(cfg.AccessKeyId, cfg.AccessKeySecret),
	)
	if err != nil {
		return nil, err
	}
	request := requests.NewCommonRequest()
	request.Method = "POST"
	request.Scheme = "HTTPS"
	request.Domain = "nls-meta.cn-shanghai.aliyuncs.com"
	if s.TokenURL != nil {
		request.Domain = s.TokenURL.Host
		request.Scheme = s.TokenURL.Scheme
	}
	request.ApiName = "CreateToken"
	request.Version = "2019-02-28"
	response, err := client.ProcessCommonRequest(request)
	if err != nil {
		return nil, err
	}
	var tr TokenResult
	if err = sonic.Unmarshal(response.GetHttpContentBytes(), &tr); err != nil {
		return nil, err
	}
	if tr.ErrMsg != "" {
		return nil, errors.New(tr.ErrMsg)
	}
	if tr.Token.Id == "" {
		return nil, errors.New("阿里云语音令牌为空")
	}
	if ttl := time.Until(time.Unix(tr.Token.ExpireTime, 0)) - 10*time.Second; ttl > 0 {
		tokenBytes, _ := sonic.Marshal(tr.Token)
		_ = s.Tokens.Put(ctx, IsiTokenCacheKey, string(tokenBytes), ttl)
	}
	return &tr, nil
}

package aliyun

import (
	"context"
	"errors"
	"net/http"
	"net/url"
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

// requestTransport propagates session cancellation through the SDK, whose request
// does not accept a context. Each SDK client issues one token request.
type requestTransport struct{ ctx context.Context }

func (t requestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return http.DefaultTransport.RoundTrip(req.WithContext(t.ctx))
}

// GetToken uses the selected token cache for the full lifetime of the service.
func (s *Service) GetToken(ctx context.Context) (*TokenResult, error) {
	if data, err := s.Tokens.Get(ctx, IsiTokenCacheKey); err == nil {
		var token Token
		if sonic.Unmarshal([]byte(data), &token) == nil && token.Id != "" && token.ExpireTime > time.Now().Unix() {
			return &TokenResult{Token: token}, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cfg := s.Config.ThirdParty.TTS.Provider.Aliyun
	opts := sdk.NewConfig()
	// The legacy SDK builds its HTTP request without the caller's context.
	requestCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	opts.Transport = requestTransport{ctx: requestCtx}
	client, err := sdk.NewClientWithOptions("cn-shanghai", opts, credentials.NewStaticAKCredentialsProvider(cfg.AccessKeyId, cfg.AccessKeySecret))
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

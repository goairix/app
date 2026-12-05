package wx

import (
	"context"
	"testing"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/goairix/app/internal/infrastructure/config"
)

func TestMiniProgramRetriesAfterFailureAndRefreshesChangedConfig(t *testing.T) {
	previous := config.Current()
	config.Publish(&config.Config{})
	t.Cleanup(func() { config.Publish(previous) })

	login := NewLogin(nil, "")
	client, err := login.miniProgram()
	if err == nil {
		t.Fatal("expected missing credentials to return an error")
	}
	if client != nil {
		t.Fatal("expected no client when credentials are missing")
	}

	valid := &config.Config{}
	valid.ThirdParty.Wx.MiniProgram.AppId = "first-app"
	valid.ThirdParty.Wx.MiniProgram.Secret = "first-secret"
	config.Publish(valid)
	first, err := login.miniProgram()
	if err != nil || first == nil {
		t.Fatalf("expected initialization to recover, got client=%v error=%v", first, err)
	}
	if first.Config().AppID != "first-app" || first.Config().AppSecret != "first-secret" {
		t.Fatalf("unexpected first client config: %+v", first.Config())
	}

	again, err := login.miniProgram()
	if err != nil || again != first {
		t.Fatalf("expected to reuse client for unchanged config, got client=%v error=%v", again, err)
	}

	updated := &config.Config{}
	updated.ThirdParty.Wx.MiniProgram.AppId = "second-app"
	updated.ThirdParty.Wx.MiniProgram.Secret = "first-secret"
	config.Publish(updated)
	second, err := login.miniProgram()
	if err != nil || second == nil || second == first {
		t.Fatalf("expected a new client after config change, got client=%v error=%v", second, err)
	}
	if second.Config().AppID != "second-app" {
		t.Fatalf("expected second app ID, got %q", second.Config().AppID)
	}
}

type cachedSession struct {
	redis.UniversalClient
	readKeys []string
}

func (c *cachedSession) Exists(ctx context.Context, keys ...string) *redis.IntCmd {
	c.readKeys = append(c.readKeys, keys...)
	return redis.NewIntResult(1, nil)
}

func (c *cachedSession) Get(ctx context.Context, key string) *redis.StringCmd {
	c.readKeys = append(c.readKeys, key)
	return redis.NewStringResult("session-id", nil)
}

func (c *cachedSession) HGetAll(ctx context.Context, key string) *redis.MapStringStringCmd {
	c.readKeys = append(c.readKeys, key)
	return redis.NewMapStringStringResult(map[string]string{"openid": "wx-user", "union_id": "union-id"}, nil)
}

func TestLoginReadsSessionWithOriginalRedisAndPrefix(t *testing.T) {
	client := &cachedSession{}
	login := NewLogin(client, "original")
	previous := config.Current()
	t.Cleanup(func() { config.Publish(previous) })
	updated := &config.Config{}
	updated.Redis.Cache.KeyPrefix = "updated"
	config.Publish(updated)

	openID, unionID, err := login.IDsByCode(t.Context(), "issued-code")
	require.NoError(t, err)
	require.Equal(t, "wx-user", openID)
	require.Equal(t, "union-id", unionID)
	require.Equal(t, []string{"original:user:wx:login:code:issued-code", "original:user:wx:login:code:issued-code", "wx:mini_program_session_key:session-id"}, client.readKeys)
}

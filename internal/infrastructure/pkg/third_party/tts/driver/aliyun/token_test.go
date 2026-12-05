package aliyun

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/cache"
)

// waitingContext signals when a caller starts selecting on cancellation.
type waitingContext struct {
	context.Context
	once    sync.Once
	waiting chan struct{}
}

func (ctx *waitingContext) Done() <-chan struct{} {
	ctx.once.Do(func() { close(ctx.waiting) })
	return ctx.Context.Done()
}

func newTokenService(t *testing.T, handler http.HandlerFunc) *Service {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	endpoint, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	cfg := new(config.Config)
	cfg.ThirdParty.TTS.Provider.Aliyun.AccessKeyId = "key"
	cfg.ThirdParty.TTS.Provider.Aliyun.AccessKeySecret = "secret"
	return &Service{
		Config:   cfg,
		Tokens:   cache.NewMemoryCache(),
		TokenURL: endpoint,
	}
}

func TestSessionsShareTokenRefreshWhenFirstSessionDisconnects(t *testing.T) {
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	service := newTokenService(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
			_, _ = fmt.Fprintf(
				w,
				`{"Token":{"Id":"shared","ExpireTime":%d}}`,
				time.Now().Add(time.Hour).Unix(),
			)
		case <-r.Context().Done():
		}
	})
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	first, cancel := context.WithCancel(ctx)
	defer cancel()
	firstResult := make(chan error, 1)
	go func() {
		_, err := service.NewSpeech(first)
		firstResult <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("first request did not start")
	}
	const sessions = 8
	results := make(chan error, sessions)
	for range sessions {
		follower := &waitingContext{
			Context: ctx,
			waiting: make(chan struct{}),
		}
		go func() {
			speech, err := service.NewSpeech(follower)
			if err == nil && speech.connectionToken != "shared" {
				err = errors.New("wrong connection token")
			}
			results <- err
		}()
		select {
		case <-follower.waiting:
		case <-ctx.Done():
			t.Fatal("session did not join refresh")
		}
	}
	cancel()
	select {
	case err := <-firstResult:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("first caller returned %v", err)
		}
	case <-ctx.Done():
		t.Fatal("first caller did not return on cancellation")
	}
	// Release the provider only after the canceled session has left the shared refresh.
	unblock()
	for range sessions {
		select {
		case err := <-results:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("session did not receive token")
		}
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("provider received %d token requests", n)
	}
}

func TestLastSessionCancelsTokenRequest(t *testing.T) {
	started, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	defer close(release)
	var calls atomic.Int32
	service := newTokenService(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) > 1 {
			_, _ = fmt.Fprintf(
				w,
				`{"Token":{"Id":"fresh","ExpireTime":%d}}`,
				time.Now().Add(time.Hour).Unix(),
			)
			return
		}
		close(started)
		select {
		case <-r.Context().Done():
			close(canceled)
		case <-release:
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := service.NewSpeech(ctx)
		result <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("provider request did not start")
	}
	cancel()
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("provider request outlived all sessions")
	}
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("session returned %v", err)
	}
	for range 2 {
		token, err := service.GetToken(t.Context())
		if err != nil || token.Token.Id != "fresh" {
			t.Fatalf("next session received %v, %v", token, err)
		}
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("token requests after cancel and recovery = %d", n)
	}
}

// firstTokenMiss emulates a read that missed just before another session filled the cache.
type firstTokenMiss struct {
	cache.Cache
	lookups atomic.Int32
}

func (c *firstTokenMiss) Get(ctx context.Context, key string) (string, error) {
	if c.lookups.Add(1) == 1 {
		return "", cache.ErrKeyNotExist
	}
	return c.Cache.Get(ctx, key)
}

func TestTokenRefreshRechecksCacheBeforeContactingProvider(t *testing.T) {
	s := newTokenService(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("refresh ignored token already present in cache")
		w.WriteHeader(http.StatusBadRequest)
	})
	c := &firstTokenMiss{Cache: s.Tokens}
	s.Tokens = c
	data := fmt.Sprintf(`{"Id":"cached","ExpireTime":%d}`, time.Now().Add(time.Hour).Unix())
	if err := c.Put(t.Context(), IsiTokenCacheKey, data, time.Hour); err != nil {
		t.Fatal(err)
	}
	token, err := s.GetToken(t.Context())
	if err != nil || token.Token.Id != "cached" {
		t.Fatalf("got token %v, %v", token, err)
	}
}

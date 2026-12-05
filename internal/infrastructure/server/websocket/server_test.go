package websocket

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	configclient "github.com/goairix/config"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
	"github.com/spf13/viper"

	"github.com/goairix/app/internal/application/passport/dto/command"
	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/cache"
	"github.com/goairix/app/internal/infrastructure/pkg/third_party/tts/driver/aliyun"
	"github.com/goairix/app/internal/infrastructure/pkg/websocket/message"
	ws "github.com/goairix/app/internal/interfaces/websocket"
)

type verifier func(context.Context, *command.VerifyTokenCommand) (map[string]any, error)

func (v verifier) VerifyToken(ctx context.Context, cmd *command.VerifyTokenCommand) (map[string]any, error) {
	return v(ctx, cmd)
}

func verified(_ context.Context, cmd *command.VerifyTokenCommand) (map[string]any, error) {
	if cmd.Token != "valid" || cmd.UserType != "user" {
		return nil, errors.New("unauthorized")
	}
	return map[string]any{"user_id": "user"}, nil
}

func dial(s *Server) (*websocket.Conn, error) {
	c, resp, err := websocket.DefaultDialer.Dial("ws://"+s.Addr()+"/ws/v1/message?token=valid", nil)
	if resp != nil {
		_ = resp.Body.Close()
	}
	return c, err
}

func expectClosed(t *testing.T, c *websocket.Conn) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err := c.ReadMessage(); !websocket.IsCloseError(
		err,
		websocket.CloseAbnormalClosure,
		websocket.CloseGoingAway,
		websocket.CloseNormalClosure,
	) {
		t.Fatalf("client did not observe server close: %v", err)
	}
}

func TestStopWaitsForConcurrentUpgrade(t *testing.T) {
	cfg := new(config.Config)
	cfg.Server.WebSocket.Host = "127.0.0.1"
	entered, release := make(chan struct{}), make(chan struct{})
	s := NewServer(
		cfg,
		ws.NewWebSocket(
			verifier(func(ctx context.Context, c *command.VerifyTokenCommand) (map[string]any, error) {
				close(entered)
				<-release
				return verified(ctx, c)
			}),
		),
		nil,
	)
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	handshake := make(chan *websocket.Conn, 1)
	go func() {
		conn, _ := dial(s)
		handshake <- conn
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("authentication did not start")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	err := s.Stop(ctx)
	close(release)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stop returned before handshake finished: %v", err)
	}
	ctx, cancel = context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := s.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if c := <-handshake; c != nil {
		defer func() { _ = c.Close() }()
		expectClosed(t, c)
	}
}

func TestStopImmediatelyAfterStartReleasesListener(t *testing.T) {
	cfg := new(config.Config)
	cfg.Server.WebSocket.Host = "127.0.0.1"
	for range 32 {
		s := NewServer(cfg, ws.NewWebSocket(verifier(verified)), nil)
		if err := s.Start(); err != nil {
			t.Fatal(err)
		}
		if err := s.Stop(t.Context()); err != nil {
			t.Fatal(err)
		}
		l, err := net.Listen("tcp", s.Addr())
		if err != nil {
			t.Fatalf("listener still bound after Stop: %v", err)
		}
		_ = l.Close()
	}
}

func startSpeech(t *testing.T, s *Server) *websocket.Conn {
	t.Helper()
	c, err := dial(s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if err := c.WriteMessage(
		websocket.TextMessage,
		[]byte(`{"type":"speech","body":{"action":"start"}}`),
	); err != nil {
		t.Fatal(err)
	}
	var reply message.Message
	if err := c.ReadJSON(
		&reply,
	); err != nil || reply.Type != "message" ||
		reply.Data != `{"content":"","is_end":false}` {
		t.Fatalf("speech start: %+v, %v", reply, err)
	}
	return c
}

type speechCloud struct {
	tokenCalls     atomic.Int64
	stopped        chan struct{}
	formats        chan string
	tokenURL       *url.URL
	recognitionURL string
}

// newSpeechCloud receives the signed CreateToken call and the SDK's recognition protocol.
func newSpeechCloud(t *testing.T) *speechCloud {
	t.Helper()
	remote := &speechCloud{
		stopped: make(chan struct{}, 2),
		formats: make(chan string, 2),
	}
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Acs-Action") != "CreateToken" {
			t.Errorf("token action = %q", r.Header.Get("X-Acs-Action"))
		}
		remote.tokenCalls.Add(1)
		_, _ = fmt.Fprintf(
			w,
			`{"Token":{"Id":"test-token","ExpireTime":%d}}`,
			time.Now().Add(time.Hour).Unix(),
		)
	}))
	t.Cleanup(cloud.Close)
	remote.tokenURL, _ = url.Parse(cloud.URL)

	recognizer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-NLS-Token"); got != "test-token" {
			t.Errorf("stream token %q", got)
		}
		up := websocket.Upgrader{}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = c.Close() }()
		_ = c.SetReadDeadline(time.Now().Add(8 * time.Second))
		var cmd struct {
			Header  struct{ Name, AppKey string }
			Payload struct{ Format string }
		}
		if err := c.ReadJSON(
			&cmd,
		); err != nil || cmd.Header.Name != "StartRecognition" ||
			cmd.Header.AppKey != "app" {
			t.Errorf("recognition start=%+v err=%v", cmd, err)
			return
		}
		remote.formats <- cmd.Payload.Format
		if err := c.WriteMessage(
			websocket.TextMessage,
			[]byte(`{"header":{"namespace":"SpeechRecognizer","name":"RecognitionStarted"}}`),
		); err != nil {
			t.Error(err)
			return
		}
		if err := c.ReadJSON(&cmd); err != nil || cmd.Header.Name != "StopRecognition" {
			t.Errorf("recognition stop=%+v err=%v", cmd, err)
			return
		}
		if _, _, err := c.ReadMessage(); err == nil {
			t.Error("recognition connection remains open")
			return
		}
		remote.stopped <- struct{}{}
	}))
	t.Cleanup(recognizer.Close)
	remote.recognitionURL = "ws" + strings.TrimPrefix(recognizer.URL, "http")

	return remote
}

func (c *speechCloud) configure(s *Server) {
	s.cloud.TokenURL = c.tokenURL
	s.cloud.RecognitionURL = c.recognitionURL
}

type updates chan []byte

func (u updates) Load(context.Context) ([]byte, error) { return nil, nil }

func (u updates) Close() error { return nil }

func (u updates) Watch(ctx context.Context, apply func([]byte)) error {
	for {
		select {
		case v := <-u:
			apply(v)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

var sourceID atomic.Int64

func TestRunningSpeechUsesStartupCacheAndDrains(t *testing.T) {
	u := make(updates, 1)
	source := "speech" + strconv.FormatInt(sourceID.Add(1), 10)
	configclient.Register(source, func(*viper.Viper) (configclient.Source, string, error) { return u, "test", nil })
	t.Chdir(t.TempDir())
	t.Setenv("CONFIG_CENTER_TYPE", source)
	// A connection to the disabled Redis endpoint must be observable.
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = probe.Close() }()
	var dials atomic.Int64
	go func() {
		for {
			c, err := probe.Accept()
			if err != nil {
				return
			}
			dials.Add(1)
			_ = c.Close()
		}
	}()
	t.Setenv("CACHE_REDIS_HOST", "127.0.0.1")
	t.Setenv("CACHE_REDIS_PORT", strconv.Itoa(probe.Addr().(*net.TCPAddr).Port))
	if err := os.WriteFile("config.yaml", []byte(`server: {websocket: {enabled: true, host: 127.0.0.1, port: 0}}
redis: {enabled: false}
cache: {driver: memory}
monitor: {enabled: false}
third_party:
  tts:
    speech_provider: aliyun
    speech_voice_format: pcm
    provider: {aliyun: {app_key: app, access_key_id: key, access_key_secret: secret}}
`), 0600); err != nil {
		t.Fatal(err)
	}
	prev := config.Current()
	defer config.Publish(prev)
	r, err := config.Load("config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	// Bind an ephemeral port even if the environment configures a default port.
	cfg := *r.Config
	cfg.Server.WebSocket.Host = "127.0.0.1"
	cfg.Server.WebSocket.Port = 0
	tokens := cache.NewMemoryCache()
	s := NewServer(&cfg, ws.NewWebSocket(verifier(verified)), tokens)
	remote := newSpeechCloud(t)
	remote.configure(s)
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Stop(context.Background()) }()
	applied := make(chan struct{}, 1)
	if err := r.Watch(t.Context(), func(cfg *config.Config) {
		config.Publish(cfg)
		applied <- struct{}{}
	}); err != nil {
		t.Fatal(err)
	}
	u <- []byte("cache: {driver: redis}\nthird_party: {tts: {speech_voice_format: wav}}")
	select {
	case <-applied:
	case <-time.After(2 * time.Second):
		t.Fatal("watcher did not apply configuration")
	}
	if config.Current().Cache.Driver != "redis" {
		t.Fatal("watcher did not switch driver")
	}
	clients := []*websocket.Conn{startSpeech(t, s), startSpeech(t, s)}
	if n := dials.Load(); n != 0 {
		t.Fatalf("disabled Redis received %d connections", n)
	}
	if n := remote.tokenCalls.Load(); n != 1 {
		t.Fatalf("cloud token calls = %d, want 1", n)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := s.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	for _, c := range clients {
		if got := <-remote.formats; got != "pcm" {
			t.Fatalf("format changed after reload: %q", got)
		}
		expectClosed(t, c)
		select {
		case <-remote.stopped:
		case <-ctx.Done():
			t.Fatal("cloud stream still open after Stop")
		}
	}
	if err := s.Stop(ctx); err != nil {
		t.Fatal(err)
	}

	t.Run("restart with Redis enabled", func(t *testing.T) {
		addr := os.Getenv("APP_TEST_REDIS_ADDR")
		if addr == "" {
			t.Skip("requires APP_TEST_REDIS_ADDR")
		}
		client := redis.NewClient(&redis.Options{Addr: addr})
		defer func() { _ = client.Close() }()
		prefix := fmt.Sprintf("app-speech-test-%d", time.Now().UnixNano())
		key := prefix + ":" + aliyun.IsiTokenCacheKey
		defer client.Del(context.Background(), key)
		restart := *config.Current()
		restart.Redis.Enabled = new(true)
		restart.Server.WebSocket.Host = "127.0.0.1"
		restart.Server.WebSocket.Port = 0
		rs := NewServer(
			&restart,
			ws.NewWebSocket(verifier(verified)),
			cache.NewRedisWithClient(client, prefix),
		)
		remote.configure(rs)
		if err := rs.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rs.Stop(context.Background()) }()
		startSpeech(t, rs)
		data, err := client.Get(t.Context(), key).Result()
		if err != nil || !strings.Contains(data, "test-token") {
			t.Fatalf("Redis token %q: %v", data, err)
		}
		startSpeech(t, rs)
		for range 2 {
			if got := <-remote.formats; got != "wav" {
				t.Fatalf("restart format = %q", got)
			}
		}
		if n := remote.tokenCalls.Load(); n != 2 {
			t.Fatalf("cloud calls across restart=%d; expected one per backend", n)
		}
	})
}

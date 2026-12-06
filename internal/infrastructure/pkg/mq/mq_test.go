package mq

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	mqv2 "github.com/goairix/mq/v2"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"

	"github.com/goairix/app/internal/infrastructure/config"
)

func TestDisabledQueueHasNoAdapter(t *testing.T) {
	for _, driver := range []string{"", "memory", "amqp", "redis"} {
		client, err := Init(t.Context(), &config.Config{MessageQueue: config.MessageQueue{Driver: driver}})
		if err != nil || client != nil {
			t.Fatalf("disabled MQ driver %q returned %T, %v", driver, client, err)
		}
	}
}

func TestEnabledQueueRoundTrip(t *testing.T) {
	for _, driver := range []string{"memory", "amqp", "redis"} {
		t.Run(driver, func(t *testing.T) {
			cfg := &config.Config{
				Monitor: config.Monitor{Enabled: new(false)},
				MessageQueue: config.MessageQueue{
					Enabled: true,
					Driver:  driver,
				},
			}
			cfg.Redis.Main.Mode, cfg.Redis.Cache.Mode, cfg.Redis.MQ.Mode = "unused", "unused", "unused"
			switch driver {
			case "amqp":
				addr := os.Getenv("APP_TEST_AMQP_ADDR")
				if addr == "" {
					t.Skip("APP_TEST_AMQP_ADDR is unset")
				}
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					t.Fatal(err)
				}
				cfg.MessageQueue.Amqp.Host, cfg.MessageQueue.Amqp.Port = host, port
				cfg.MessageQueue.Amqp.Username, cfg.MessageQueue.Amqp.Password = "guest", "guest"
			case "redis":
				addr := os.Getenv("APP_TEST_REDIS_ADDR")
				if addr == "" {
					t.Skip("APP_TEST_REDIS_ADDR is unset")
				}
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					t.Fatal(err)
				}
				cfg.Redis.MQ = config.RedisItem{
					Host: host,
					Port: port,
				}
			}
			testRoundTrip(t, cfg)
		})
	}
}

func testRoundTrip(t *testing.T, cfg *config.Config) {
	t.Helper()
	client, err := Init(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close(context.Background()) })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	upstream := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: trace.TraceID{1},
		SpanID:  trace.SpanID{2},
	})
	sub := mqv2.Subscription{
		Topic: fmt.Sprintf("test.event.%d", time.Now().UnixNano()),
		Name:  QueuePrefix,
	}
	if err := client.Prepare(ctx, sub); err != nil {
		t.Fatal(err)
	}
	received := make(chan mqv2.Message, 1)
	done := make(chan error, 1)
	go func() {
		done <- client.Run(ctx, sub, func(handlerCtx context.Context, msg mqv2.Message) error {
			if got := trace.SpanContextFromContext(handlerCtx); got.TraceID() != upstream.TraceID() {
				t.Errorf("consumer trace ID = %s, want %s", got.TraceID(), upstream.TraceID())
			}
			received <- msg
			return nil
		})
	}()
	msg, err := mqv2.NewMessage(sub.Topic, []byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Publish(trace.ContextWithSpanContext(ctx, upstream), msg); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-received:
		if got.ID != msg.ID || string(got.Payload) != "hello" {
			t.Fatalf("unexpected message: %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for message")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run returned %v, want context cancellation", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not stop after cancellation")
	}
}

func TestEnabledQueueRejectsUnknownDriver(t *testing.T) {
	_, err := Init(t.Context(), &config.Config{MessageQueue: config.MessageQueue{
		Enabled: true,
		Driver:  "unknown",
	}})
	if err == nil {
		t.Fatal("unknown MQ driver should fail initialization")
	}
}

func TestClientPropagatesTraceContext(t *testing.T) {
	client, err := Init(t.Context(), &config.Config{MessageQueue: config.MessageQueue{
		Enabled: true,
		Driver:  "memory",
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close(context.Background()) })
	spanContext := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{1, 2, 3},
		SpanID:     trace.SpanID{4, 5, 6},
		TraceFlags: trace.FlagsSampled,
	})
	ctx := trace.ContextWithSpanContext(context.Background(), spanContext)
	sub := mqv2.Subscription{
		Topic: "trace.event",
		Name:  QueuePrefix,
	}
	received := make(chan trace.SpanContext, 1)
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- client.Run(runCtx, sub, func(ctx context.Context, _ mqv2.Message) error {
			received <- trace.SpanContextFromContext(ctx)
			return nil
		})
	}()
	msg, err := mqv2.NewMessage(sub.Topic, []byte("traced"))
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Publish(ctx, msg); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-received:
		if got.TraceID() != spanContext.TraceID() {
			t.Fatalf("trace ID = %s, want %s", got.TraceID(), spanContext.TraceID())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for traced message")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("trace consumer did not stop")
	}
}

func TestDisabledMonitorStartsTraceForHeaderlessDelivery(t *testing.T) {
	cfg := &config.Config{
		Monitor: config.Monitor{Enabled: new(false)},
		MessageQueue: config.MessageQueue{
			Enabled: true,
			Driver:  "memory",
		},
	}
	client, err := Init(t.Context(), cfg)
	require.NoError(t, err)
	defer func() { require.NoError(t, client.Close(t.Context())) }()

	sub := mqv2.Subscription{Topic: "external.event", Name: QueuePrefix}
	msg, err := mqv2.NewMessage(sub.Topic, []byte("untraced"))
	require.NoError(t, err)
	// Simulate an external publisher that sends no W3C headers.
	require.NoError(t, client.backend.Publish(t.Context(), msg))
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var span trace.Span
	err = client.Run(ctx, sub, func(ctx context.Context, _ mqv2.Message) error {
		span = trace.SpanFromContext(ctx)
		cancel()
		return nil
	})
	require.ErrorIs(t, err, context.Canceled)
	require.True(t, span.SpanContext().IsValid())
	require.False(t, span.IsRecording())
}

func TestCancelRabbitStartupClosesHandshake(t *testing.T) {
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()
	deadline := time.Now().Add(3 * time.Second)
	require.NoError(t, listener.SetDeadline(deadline))
	cfg := &config.Config{MessageQueue: config.MessageQueue{
		Enabled: true,
		Driver:  "amqp",
	}}
	cfg.MessageQueue.Amqp.Host, cfg.MessageQueue.Amqp.Port, err = net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		client, err := Init(ctx, cfg)
		if client != nil {
			_ = client.Close(ctx)
		}
		done <- err
	}()
	socket, err := listener.Accept()
	require.NoError(t, err)
	defer func() { _ = socket.Close() }()
	require.NoError(t, socket.SetReadDeadline(deadline))
	// 等客户端发出 AMQP 协议头，再取消正在等待 broker 响应的握手。
	var header [8]byte
	_, err = io.ReadFull(socket, header[:])
	require.NoError(t, err)
	cancel()
	_, err = socket.Read(header[:])
	require.ErrorIs(t, err, io.EOF)
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("MQ initialization did not return after cancellation")
	}
}

func TestRabbitURLPreservesCredentialsAndVirtualHost(t *testing.T) {
	cfg := &config.Config{}
	cfg.MessageQueue.Amqp.Host = "rabbit.example"
	cfg.MessageQueue.Amqp.Port = "5672"
	cfg.MessageQueue.Amqp.Username = "user@company"
	cfg.MessageQueue.Amqp.Password = "p@ss:/word"
	cfg.MessageQueue.Amqp.Vhost = "/team/prod"
	parsed, err := amqp.ParseURI(rabbitURL(cfg))
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Host != "rabbit.example" || parsed.Port != 5672 || parsed.Username != "user@company" ||
		parsed.Password != "p@ss:/word" ||
		parsed.Vhost != "/team/prod" {
		t.Fatalf("RabbitMQ URL lost configuration: %+v", parsed)
	}
}

func TestRedisMQReportsConnectionFailureAtStartup(t *testing.T) {
	// An invalid TCP service name fails deterministically without relying on an unused port.
	cfg := &config.Config{MessageQueue: config.MessageQueue{
		Enabled: true,
		Driver:  "redis",
	}}
	cfg.Redis.MQ = config.RedisItem{
		Host: "127.0.0.1",
		Port: "invalid-redis-mq-test-port",
	}
	cfg.Redis.MQ.Pool.MaxRetries = -1
	client, err := Init(t.Context(), cfg)
	if client != nil {
		_ = client.Close(t.Context())
		t.Fatal("Redis MQ started without a working connection")
	}
	if err == nil || !strings.Contains(err.Error(), "Redis MQ") {
		t.Fatalf("missing Redis MQ startup error: %v", err)
	}
}

func TestRedisMQConnectionModes(t *testing.T) {
	tests := []struct {
		name    string
		config  config.RedisItem
		wantErr bool
		check   func(*testing.T, redis.UniversalClient)
	}{
		{
			name: "standalone defaults",
			check: func(t *testing.T, client redis.UniversalClient) {
				t.Helper()
				standalone, ok := client.(*redis.Client)
				if !ok || standalone.Options().Addr != "127.0.0.1:6379" {
					t.Fatalf("unexpected standalone client: %T", client)
				}
			},
		},
		{
			name: "cluster",
			config: config.RedisItem{
				Mode:    "cluster",
				Cluster: config.ClusterConfig{Addrs: []string{"redis-1:6379", "redis-2:6379"}},
			},
			check: func(t *testing.T, client redis.UniversalClient) {
				t.Helper()
				cluster, ok := client.(*redis.ClusterClient)
				if !ok || len(cluster.Options().Addrs) != 2 {
					t.Fatalf("unexpected cluster client: %T", client)
				}
			},
		},
		{
			name:    "cluster missing addresses",
			config:  config.RedisItem{Mode: "cluster"},
			wantErr: true,
		},
		{
			name:    "sentinel missing master",
			config:  config.RedisItem{Mode: "sentinel"},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, err := newRedisClient(tt.config)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected configuration error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = client.Close() })
			tt.check(t, client)
		})
	}
}

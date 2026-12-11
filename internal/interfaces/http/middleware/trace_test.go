package middleware_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/goairix/observability/httptrace"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/logger"
	apptrace "github.com/goairix/app/internal/infrastructure/pkg/telemetry/trace"
	"github.com/goairix/app/internal/interfaces/http/dto/response/api"
	"github.com/goairix/app/internal/interfaces/http/middleware"
)

func TestTraceHandlerCustomHeaders(t *testing.T) {
	const traceID = "0123456789abcdef0123456789abcdef"
	const spanID = "1122334455667788"
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	defer func() {
		if err := tp.Shutdown(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	engine := gin.New()
	handler := middleware.TraceHandler(
		engine,
		tp,
		"test",
		httptrace.WithLegacyHeaderNames("X-Request-Trace", "X-Request-Span"),
	)
	engine.GET("/", func(c *gin.Context) {
		c.String(http.StatusOK, "%s", c.GetString("X-Trace-Id"))
	})
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Request-Trace", traceID)
	req.Header.Set("X-Request-Span", spanID)
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, req)
	if resp.Body.String() != traceID || rec.Ended()[0].Parent().SpanID().String() != spanID {
		t.Fatal("custom headers did not reach the Gin handler and server span")
	}
}

func TestTraceHandler(t *testing.T) {
	t.Chdir(t.TempDir())
	prev := config.Current()
	t.Cleanup(func() { config.Publish(prev) })
	config.Publish(&config.Config{App: config.AppConfig{Name: "trace-test"}})
	closeLog, err := logger.InitLogger(config.Current())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeLog(); err != nil {
			t.Error(err)
		}
	})
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	defer func() {
		if err := tp.Shutdown(t.Context()); err != nil {
			t.Error(err)
		}
	}()

	engine := gin.New()
	engine.Use(middleware.Recovery(), middleware.CORS())
	handler := middleware.TraceHandler(engine, tp, "trace-test")
	const traceID = "0123456789abcdef0123456789abcdef"
	engine.GET("/files/:id", func(c *gin.Context) {
		ctx := c.Request.Context()
		if got := c.GetString("X-Trace-Id"); got != traceID ||
			trace.SpanContextFromContext(ctx).TraceID().String() != got {
			t.Errorf("trace ID = %q", got)
		}
		logger.Info(ctx, "file request")
		_ = c.Error(errors.New("test handler error"))
		c.JSON(http.StatusOK, api.Success(c, "ok"))
	})
	engine.GET("/panic", func(*gin.Context) { panic("test recovery") })

	r := httptest.NewRequest("GET", "/files/123", nil)
	r.Header.Set("X-Trace-Id", traceID)
	r.Header.Set("X-Span-Id", "1122334455667788")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	var response api.Response[string]
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response.TraceID != traceID {
		t.Fatalf("response = %s, error = %v", w.Body.String(), err)
	}
	_ = logger.ZapLogger().Sync()
	data, err := os.ReadFile(config.LogPath + "/trace-test.log")
	if err != nil {
		t.Fatal(err)
	}
	var entry struct {
		TraceID string `json:"trace_id"`
	}
	if err := json.Unmarshal(data, &entry); err != nil || entry.TraceID != response.TraceID {
		t.Fatalf("log = %s, error = %v", data, err)
	}
	spans := rec.Ended()
	if len(spans) != 1 || spans[0].Name() != "/files/:id" {
		t.Fatalf("request spans = %v", spans)
	}
	attrs := map[string]string{}
	for _, attr := range spans[0].Attributes() {
		attrs[string(attr.Key)] = attr.Value.AsString()
	}
	if attrs["http.route"] != "/files/:id" || attrs["gin.errors"] == "" {
		t.Fatalf("attributes = %v", attrs)
	}

	for _, tc := range []struct {
		method, path  string
		status, count int
	}{
		{
			"OPTIONS",
			"/files/123",
			204,
			1,
		},
		{
			"GET",
			"/missing/123",
			404,
			2,
		},
		{
			"GET",
			"/panic",
			500,
			3,
		},
		{
			"CUSTOM",
			"/missing/456",
			404,
			4,
		},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.status || len(rec.Ended()) != tc.count {
			t.Fatalf(
				"%s %s: status %d, spans %d",
				tc.method,
				tc.path,
				w.Code,
				len(rec.Ended()),
			)
		}
	}
	spans = rec.Ended()
	if spans[1].Name() != "HTTP GET route not found" || spans[2].Status().Code != codes.Error {
		t.Fatalf(
			"404 name=%s, recovery status=%v",
			spans[1].Name(),
			spans[2].Status(),
		)
	}
	if name := spans[3].Name(); name != "HTTP route not found" {
		t.Fatalf("unrecognized method span name = %q", name)
	}
}

func TestPropagationWithoutRecording(t *testing.T) {
	t.Chdir(t.TempDir())
	cfg := &config.Config{App: config.AppConfig{Name: "propagation-test"}}
	cfg.Monitor.Enabled = new(false)
	closeLog, err := logger.InitLogger(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, closeLog()) })

	const inboundID = "0123456789abcdef0123456789abcdef"
	const parentID = "1122334455667788"
	engine := gin.New()
	handler := middleware.TraceHandler(engine, apptrace.PropagationProvider(), "test")
	engine.GET("/", func(c *gin.Context) {
		ctx := c.Request.Context()
		span := trace.SpanFromContext(ctx)
		require.True(t, span.SpanContext().IsValid())
		require.False(t, span.IsRecording())
		require.NotEqual(t, parentID, span.SpanContext().SpanID().String())
		logger.Info(ctx, "request")
		if c.GetHeader("traceparent") != "" {
			c.JSON(http.StatusBadRequest, api.Fail(c, "failed", api.CodeFail))
			return
		}
		c.JSON(http.StatusOK, api.Success(c, "ok"))
	})

	var ids []string
	for _, parent := range []string{"", "", "00-" + inboundID + "-" + parentID + "-01"} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("traceparent", parent)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		var response api.Response[any]
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
		_, parseErr := trace.TraceIDFromHex(response.TraceID)
		require.NoError(t, parseErr)
		require.Equal(t, response.TraceID, w.Header().Get("X-Trace-Id"))
		ids = append(ids, response.TraceID)
	}
	require.NotEqual(t, ids[0], ids[1])
	require.Equal(t, inboundID, ids[2])

	_ = logger.ZapLogger().Sync()
	data, err := os.ReadFile(config.LogPath + "/propagation-test.log")
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	require.Len(t, lines, len(ids))
	for i, line := range lines {
		var entry struct {
			TraceID string `json:"trace_id"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &entry))
		require.Equal(t, ids[i], entry.TraceID)
	}
}

func TestFilteredRequestTraceHeaders(t *testing.T) {
	const w3cID = "0123456789abcdef0123456789abcdef"
	const legacyID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const spanID = "1122334455667788"
	const traceparent = "00-" + w3cID + "-" + spanID + "-01"

	engine := gin.New()
	handler := middleware.TraceHandler(engine, apptrace.PropagationProvider(), "test")
	engine.OPTIONS("/", func(c *gin.Context) {
		sc := trace.SpanContextFromContext(c.Request.Context())
		c.String(http.StatusOK, "%s", sc.TraceState().Get("test"))
	})
	for _, tc := range []struct {
		name, w3c, legacy, span, wantID, wantState string
	}{
		{"legacy only", "", legacyID, spanID, legacyID, ""},
		{"same parent keeps tracestate", traceparent, w3cID, spanID, w3cID, "value"},
		{"legacy wins conflict", traceparent, legacyID, spanID, legacyID, ""},
		{"invalid legacy falls back to W3C", traceparent, "bad", spanID, w3cID, "value"},
		{"incomplete legacy falls back to W3C", traceparent, legacyID, "", w3cID, "value"},
		{"malformed headers start a new trace", "bad", legacyID, "bad", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodOptions, "/", nil)
			r.Header.Set("traceparent", tc.w3c)
			r.Header.Set("tracestate", "test=value")
			r.Header.Set("X-Trace-Id", tc.legacy)
			r.Header.Set("X-Span-Id", tc.span)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			gotID := w.Header().Get("X-Trace-Id")
			_, err := trace.TraceIDFromHex(gotID)
			require.NoError(t, err)
			if tc.wantID == "" {
				require.NotEqual(t, legacyID, gotID)
			} else {
				require.Equal(t, tc.wantID, gotID)
			}
			require.Equal(t, tc.wantState, w.Body.String())
		})
	}
}

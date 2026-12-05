package middleware_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/goairix/observability/httptrace"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/logger"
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

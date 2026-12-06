package middleware

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/goairix/observability/httptrace"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.40.0"
	"go.opentelemetry.io/otel/trace"

	apptrace "github.com/goairix/app/internal/infrastructure/pkg/telemetry/trace"
)

const (
	traceIdKey = "X-Trace-Id"
	spanIDKey  = "X-Span-Id"
)

var w3c = propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{})

// TraceHandler 在注册路由前安装 Gin 适配层，并返回供 http.Server 使用的追踪 handler。
func TraceHandler(
	engine *gin.Engine,
	tp trace.TracerProvider,
	serverName string,
	opts ...otelhttp.Option,
) http.Handler {
	engine.ContextWithFallback = true
	fallback := apptrace.PropagationProvider().Tracer(serverName)
	engine.Use(func(c *gin.Context) {
		ctx := c.Request.Context()
		span := trace.SpanFromContext(ctx)
		if !span.SpanContext().IsValid() {
			// Filtered requests still need a trace ID for responses and local logs.
			ctx = incomingContext(c.Request)
			ctx, span = fallback.Start(ctx, "HTTP", trace.WithSpanKind(trace.SpanKindServer))
			defer span.End()
			c.Request = c.Request.WithContext(ctx)
		}
		id := span.SpanContext().TraceID().String()
		c.Set(traceIdKey, id)
		c.Header(traceIdKey, id)
		if route := c.FullPath(); route != "" {
			span.SetName(route)
			span.SetAttributes(semconv.HTTPRoute(route))
		} else {
			switch c.Request.Method {
			case http.MethodGet,
				http.MethodHead,
				http.MethodPost,
				http.MethodPut,
				http.MethodPatch,
				http.MethodDelete,
				http.MethodConnect,
				http.MethodTrace:
				span.SetName("HTTP " + c.Request.Method + " route not found")
			default:
				span.SetName("HTTP route not found")
			}
		}
		c.Next()
		if len(c.Errors) > 0 {
			span.SetAttributes(attribute.String("gin.errors", c.Errors.String()))
		}
	})
	defaults := []otelhttp.Option{
		httptrace.WithLegacyHeaderNames(traceIdKey, spanIDKey),
		otelhttp.WithServerName(serverName),
		otelhttp.WithFilter(func(r *http.Request) bool { return r.Method != http.MethodOptions }),
	}
	return httptrace.NewHandler(engine, tp, append(defaults, opts...)...)
}

// incomingContext follows httptrace's precedence for requests without an instrumented server span.
func incomingContext(r *http.Request) context.Context {
	ctx := w3c.Extract(r.Context(), propagation.HeaderCarrier(r.Header))
	traceID, traceErr := trace.TraceIDFromHex(r.Header.Get(traceIdKey))
	spanID, spanErr := trace.SpanIDFromHex(r.Header.Get(spanIDKey))
	if traceErr != nil || spanErr != nil {
		return ctx
	}
	parent := trace.SpanContextFromContext(ctx)
	if parent.IsRemote() && parent.TraceID() == traceID && parent.SpanID() == spanID {
		return ctx
	}
	return trace.ContextWithRemoteSpanContext(ctx, trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    traceID,
		SpanID:     spanID,
		TraceFlags: trace.FlagsSampled,
	}))
}

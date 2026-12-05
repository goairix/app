package middleware

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/goairix/observability/httptrace"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"
	semconv "go.opentelemetry.io/otel/semconv/v1.40.0"
	"go.opentelemetry.io/otel/trace"
)

const (
	traceIdKey     string = "X-Trace-Id"
	traceSpanIdKey string = "X-Span-Id"
)

// TraceHandler 在注册路由前安装 Gin 适配层，并返回供 http.Server 使用的追踪 handler。
func TraceHandler(
	engine *gin.Engine,
	tp trace.TracerProvider,
	serverName string,
	opts ...otelhttp.Option,
) http.Handler {
	engine.Use(func(c *gin.Context) {
		span := trace.SpanFromContext(c.Request.Context())
		c.Set(traceIdKey, span.SpanContext().TraceID().String())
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
		httptrace.WithLegacyHeaderNames(traceIdKey, traceSpanIdKey),
		otelhttp.WithServerName(serverName),
		otelhttp.WithFilter(func(r *http.Request) bool { return r.Method != http.MethodOptions }),
	}
	return httptrace.NewHandler(engine, tp, append(defaults, opts...)...)
}

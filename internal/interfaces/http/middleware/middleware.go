package middleware

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/metrics"
	"github.com/goairix/app/internal/interfaces/http/dto/response/api"
)

// Logger 日志中间件
func Logger() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		path := c.Request.URL.Path
		method := c.Request.Method

		c.Next()

		end := time.Now()
		// 记录请求日志
		statusCode := c.Writer.Status()

		// 状态码颜色
		var statusColor string
		switch {
		case statusCode >= 200 && statusCode < 300:
			statusColor = "\033[97;42m" // 绿色
		case statusCode >= 300 && statusCode < 400:
			statusColor = "\033[90;47m" // 白色
		case statusCode >= 400 && statusCode < 500:
			statusColor = "\033[97;43m" // 黄色
		default:
			statusColor = "\033[97;41m" // 红色
		}

		// 方法颜色
		var methodColor string
		switch method {
		case http.MethodGet:
			methodColor = "\033[97;44m" // 蓝色
		case http.MethodPost:
			methodColor = "\033[97;42m" // 绿色
		case http.MethodPut:
			methodColor = "\033[97;43m" // 黄色
		case http.MethodDelete:
			methodColor = "\033[97;41m" // 红色
		case http.MethodPatch:
			methodColor = "\033[97;45m" // 紫色
		case http.MethodHead:
			methodColor = "\033[97;46m" // 青色
		default:
			methodColor = "\033[97;44m" // 蓝色
		}

		// 重置颜色
		const resetColor = "\033[0m"

		var sb strings.Builder
		sb.Grow(256)
		sb.WriteString("[GIN] ")
		sb.WriteString(end.Format("2006/01/02 - 15:04:05"))
		sb.WriteString(" | ")
		sb.WriteString(methodColor)
		sb.WriteString(method)
		sb.WriteString(resetColor)
		sb.WriteString(" | ")
		sb.WriteString(path)
		sb.WriteString(" | ")
		sb.WriteString(c.ClientIP())
		sb.WriteString(" | ")
		sb.WriteString(c.Request.UserAgent())
		sb.WriteString(" | ")
		sb.WriteString(end.Sub(start).String())
		sb.WriteString(" | ")
		sb.WriteString(statusColor)
		sb.WriteString(strconv.Itoa(statusCode))
		sb.WriteString(resetColor)
		sb.WriteString(" | trace_id=")
		sb.WriteString(c.GetString(traceIdKey))
		sb.WriteString(" | ")
		sb.WriteString(c.Errors.String())
		sb.WriteByte('\n')

		_, _ = gin.DefaultWriter.Write([]byte(sb.String()))
	}
}

// BodyLimit 限制普通接口请求体最大字节数，防止恶意超大 JSON 请求导致内存暴涨。
func BodyLimit(maxBytes int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if maxBytes > 0 && c.Request != nil && c.Request.Body != nil {
			if c.Request.ContentLength > maxBytes {
				c.AbortWithStatusJSON(
					http.StatusRequestEntityTooLarge,
					api.Fail(c.Request.Context(), "请求体过大", api.CodeFail),
				)
				return
			}
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes)
		}
		c.Next()
	}
}

// Recovery 恢复中间件
func Recovery() gin.HandlerFunc {
	return gin.Recovery()
}

// CORS 跨域中间件
func CORS() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Writer.Header().Set("Access-Control-Allow-Origin", "*")
		c.Writer.Header().Set("Access-Control-Allow-Credentials", "true")
		c.Writer.Header().Set(
			"Access-Control-Allow-Headers",
			"Content-Type, Content-Length, Accept-Encoding, X-CSRF-Token, Authorization, accept, origin, Cache-Control, X-Requested-With, Traceparent, Tracestate, Baggage, X-Trace-Id, X-Span-Id",
		)
		c.Writer.Header().Set("Access-Control-Expose-Headers", "X-Trace-Id")
		c.Writer.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS, GET, PUT, DELETE")

		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}

		c.Next()
	}
}

var (
	// httpRequestCounter HTTP请求计数器
	httpRequestCounter metric.Int64Counter
	// httpRequestDuration HTTP请求耗时直方图
	httpRequestDuration metric.Float64Histogram
	// httpRequestsInflight 当前并发处理的请求数
	httpRequestsInflight metric.Int64UpDownCounter
	httpMetricsOnce      sync.Once
)

func initHTTPMetrics() {
	m := metrics.Meter()
	if m == nil {
		return
	}
	c, _ := m.Int64Counter("http.server.requests_total")
	h, _ := m.Float64Histogram("http.server.duration", metric.WithUnit("s"))
	u, _ := m.Int64UpDownCounter("http.server.inflight")
	httpRequestCounter = c
	httpRequestDuration = h
	httpRequestsInflight = u
}

// normalizeHTTPMethod 将非标准 HTTP Method 归一化为 "_OTHER"，避免高基数指标内存泄漏。
func normalizeHTTPMethod(method string) string {
	switch method {
	case http.MethodGet,
		http.MethodHead,
		http.MethodPost,
		http.MethodPut,
		http.MethodPatch,
		http.MethodDelete,
		http.MethodConnect,
		http.MethodOptions,
		http.MethodTrace:
		return method
	default:
		return "_OTHER"
	}
}

// Metrics 指标中间件
func Metrics() gin.HandlerFunc {
	httpMetricsOnce.Do(initHTTPMetrics)
	return func(c *gin.Context) {
		if httpRequestCounter == nil || httpRequestDuration == nil || httpRequestsInflight == nil {
			return
		}

		route := c.FullPath()
		method := normalizeHTTPMethod(c.Request.Method)

		ctx := context.Background()

		attrs := make([]attribute.KeyValue, 2, 3)
		attrs[0] = attribute.String("http.request.method", method)
		attrs[1] = attribute.String("http.route", route)

		inflightAttrs := metric.WithAttributes(attrs...)
		httpRequestsInflight.Add(ctx, 1, inflightAttrs)

		start := time.Now()

		defer func() {
			httpRequestsInflight.Add(ctx, -1, inflightAttrs)

			duration := time.Since(start).Seconds()
			status := c.Writer.Status()

			attrs = append(attrs, attribute.String("http.response.status_code", strconv.Itoa(status)))

			requestAttrs := metric.WithAttributes(attrs...)
			httpRequestCounter.Add(ctx, 1, requestAttrs)
			httpRequestDuration.Record(ctx, duration, requestAttrs)
		}()

		c.Next()
	}
}

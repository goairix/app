package trace

import (
	"context"

	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

var tracer trace.Tracer

func SetTracer(t trace.Tracer) { tracer = t }

func Tracer() trace.Tracer {
	if tracer == nil {
		// 返回一个 no-op tracer 而不是 nil
		return noop.NewTracerProvider().Tracer("")
	}
	return tracer
}

// ParseContextTraceId 从上下文获取 traceId
func ParseContextTraceId(ctx context.Context) string {
	if id, ok := ctx.Value("X-Trace-Id").(string); ok {
		return id
	}
	if sc := trace.SpanContextFromContext(ctx); sc.HasTraceID() {
		return sc.TraceID().String()
	}
	return ""
}

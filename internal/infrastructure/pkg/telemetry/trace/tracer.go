package trace

import (
	"context"
	"sync/atomic"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

type tracerHolder struct {
	tracer trace.Tracer
}

var (
	propagationProvider = sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.NeverSample()))
	defaultTracer       = propagationProvider.Tracer("application")
	tracerStore         atomic.Pointer[tracerHolder]
)

// PropagationProvider creates valid span contexts without recording or exporting spans.
func PropagationProvider() trace.TracerProvider { return propagationProvider }

// SetTracer installs the application's configured tracer during startup.
func SetTracer(t trace.Tracer) {
	if t == nil {
		tracerStore.Store(nil)
		return
	}
	tracerStore.Store(&tracerHolder{tracer: t})
}

// Tracer returns the application tracer, including when telemetry export is disabled.
func Tracer() trace.Tracer {
	if h := tracerStore.Load(); h != nil && h.tracer != nil {
		return h.tracer
	}
	return defaultTracer
}

// ParseContextTraceId returns the trace ID of the current span.
func ParseContextTraceId(ctx context.Context) string {
	if sc := trace.SpanContextFromContext(ctx); sc.HasTraceID() {
		return sc.TraceID().String()
	}
	return ""
}

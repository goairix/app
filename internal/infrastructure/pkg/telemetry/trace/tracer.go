package trace

import (
	"context"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

var propagationProvider = sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.NeverSample()))

// PropagationProvider creates valid span contexts without recording or exporting spans.
func PropagationProvider() trace.TracerProvider { return propagationProvider }

var tracer trace.Tracer

// SetTracer installs the application's configured tracer during startup.
func SetTracer(t trace.Tracer) { tracer = t }

// Tracer returns the application tracer, including when telemetry export is disabled.
func Tracer() trace.Tracer {
	if tracer == nil {
		return propagationProvider.Tracer("application")
	}
	return tracer
}

// ParseContextTraceId returns the trace ID of the current span.
func ParseContextTraceId(ctx context.Context) string {
	if sc := trace.SpanContextFromContext(ctx); sc.HasTraceID() {
		return sc.TraceID().String()
	}
	return ""
}

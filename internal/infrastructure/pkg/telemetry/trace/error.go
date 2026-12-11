package trace

import (
	"runtime"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// Error sets the error status on the span and adds an event with the error details.
func Error(err error, span trace.Span) {
	if err == nil || span == nil || !span.IsRecording() {
		return
	}

	_, file, line, _ := runtime.Caller(1)
	msg := err.Error()
	attrs := []attribute.KeyValue{
		attribute.String("error.message", msg),
		attribute.String("error.file", file),
		attribute.Int64("error.line", int64(line)),
	}

	span.SetAttributes(attrs...)
	span.AddEvent("Error occurred", trace.WithAttributes(attrs...))
	span.SetStatus(codes.Error, msg)
}

package request_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/baggage"
	"go.opentelemetry.io/otel/propagation"
	oteltrace "go.opentelemetry.io/otel/trace"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/request"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/trace"
)

func TestOutgoingTraceWithExportDisabled(t *testing.T) {
	cfg := &config.Config{App: config.AppConfig{Name: "local"}}
	m, err := telemetry.InitMonitor(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := m.Shutdown(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	bag, err := baggage.Parse("tenant=sample")
	if err != nil {
		t.Fatal(err)
	}
	parent, cancel := context.WithTimeout(baggage.ContextWithBaggage(t.Context(), bag), time.Second)
	defer cancel()
	ctx, span := trace.Tracer().Start(parent, "parent")
	defer span.End()
	if !span.SpanContext().IsValid() {
		t.Fatal("missing local span")
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		extracted := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		sc := oteltrace.SpanContextFromContext(extracted)
		if !sc.IsRemote() ||
			sc.TraceID() != span.SpanContext().TraceID() ||
			sc.SpanID() == span.SpanContext().SpanID() ||
			r.Header.Get("X-Custom-Trace") != sc.TraceID().String() ||
			r.Header.Get("X-Custom-Span") != sc.SpanID().String() {
			t.Errorf("incorrect outgoing span: %v", r.Header)
		}
		if baggage.FromContext(extracted).Member("tenant").Value() != "sample" {
			t.Error("missing baggage")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer s.Close()
	opts := []request.Option{request.WithTraceContext(ctx), request.WithTracer("X-Custom-Trace", "X-Custom-Span")}
	if _, _, err := request.Request(s.URL, "GET", nil, opts...); err != nil {
		t.Fatal(err)
	}
	if _, err := request.StreamRequest(
		s.URL,
		"GET",
		nil,
		func([]byte) error { return nil },
		opts...,
	); err != nil {
		t.Fatal(err)
	}
}

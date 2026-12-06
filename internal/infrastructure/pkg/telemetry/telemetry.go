package telemetry

import (
	"context"

	"github.com/goairix/observability"
	otlog "github.com/goairix/observability/log"
	otmetrics "github.com/goairix/observability/metrics"
	ottrace "github.com/goairix/observability/trace"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	oteltrace "go.opentelemetry.io/otel/trace"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/metrics"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/resource"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/trace"
)

type Monitor = observability.Runtime

// InitMonitor installs the configured providers. A disabled monitor owns no runtime.
func InitMonitor(ctx context.Context, cfg *config.Config) (*Monitor, error) {
	m := cfg.Monitor
	if !m.IsEnabled() {
		trace.SetTracer(trace.PropagationProvider().Tracer(cfg.App.Name))
		return nil, nil
	}
	service := observability.Service{
		Name:        resource.ServiceName(cfg),
		Version:     m.ServiceVersion,
		Environment: cfg.App.Environment,
	}
	r, err := observability.New(
		ctx,
		service,
		ottrace.New(ottrace.Config{
			Enabled:  m.Tracer.OtlpEnabled,
			Endpoint: m.Tracer.OtlpEndpoint,
			Protocol: m.Tracer.OtlpProtocol,
		}),
		otmetrics.New(otmetrics.Config{
			Enabled:  m.Metrics.OtlpEnabled,
			Endpoint: m.Metrics.OtlpEndpoint,
			Protocol: m.Metrics.OtlpProtocol,
			Interval: m.Metrics.OtlpInterval,
		}),
		otlog.New(otlog.Config{
			Enabled:  m.Log.OtlpEnabled,
			Endpoint: m.Log.OtlpEndpoint,
			Protocol: m.Log.OtlpProtocol,
		}),
	)
	if err != nil {
		return nil, err
	}
	otel.SetTracerProvider(r.TracerProvider)
	otel.SetMeterProvider(r.MeterProvider)
	otel.SetLoggerProvider(r.LoggerProvider)
	otel.SetTextMapPropagator(
		propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}),
	)
	trace.SetTracer(r.TracerProvider.Tracer(service.Name, oteltrace.WithInstrumentationVersion(service.Version)))
	metrics.SetMeter(r.MeterProvider.Meter(cfg.App.Name))
	return r, nil
}

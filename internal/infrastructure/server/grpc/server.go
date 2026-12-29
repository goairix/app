package grpc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/goairix/rpc"
	"github.com/goairix/rpc/metrics"
	"github.com/goairix/rpc/naming"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"

	"github.com/goairix/app/internal/infrastructure/config"
	telemetryMetrics "github.com/goairix/app/internal/infrastructure/pkg/telemetry/metrics"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/trace"
	"github.com/goairix/app/internal/infrastructure/server"
	services "github.com/goairix/app/internal/interfaces/grpc"
)

// Server owns local gRPC transport and the metadata of the handlers bound to it.
type Server struct {
	config    *config.Config
	handlers  *services.ServiceRegistry
	transport rpc.Server
	services  []naming.Instance
	bound     string
	serving   *server.Serving
}

// NewServer constructs a local transport. Start binds its handlers and listener.
func NewServer(cfg *config.Config, handlers *services.ServiceRegistry) *Server {
	return &Server{
		config:   cfg,
		handlers: handlers,
	}
}

func (s *Server) IsEnabled() bool { return s.config.Server.GRPC.Enabled }

func (s *Server) Name() string { return "gRPC" }

// Services returns the logical discovery metadata of the handlers on this listener.
func (s *Server) Services() []naming.Instance { return s.services }

// Serving reports readiness and the final Serve result.
func (s *Server) Serving() *server.Serving { return s.serving }

func (s *Server) Addr() string {
	if s.bound != "" {
		return s.bound
	}
	return server.ListenAddress(s.config.Server.GRPC.Host, s.config.Server.GRPC.Port)
}

func (s *Server) Start() error {
	isProd := s.config.App.Environment == config.Prod
	var rpcLog *slog.Logger
	if isProd {
		rpcLog = slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	} else {
		rpcLog = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}

	tracingOptions := []otelgrpc.Option{
		otelgrpc.WithTracerProvider(trace.PropagationProvider()),
		otelgrpc.WithMeterProvider(noop.NewMeterProvider()),
		otelgrpc.WithPropagators(propagation.NewCompositeTextMapPropagator(
			propagation.TraceContext{},
			propagation.Baggage{},
		)),
	}
	var recorder *metrics.Recorder
	if s.config.Monitor.IsEnabled() {
		var err error
		recorder, err = metrics.NewRecorder(telemetryMetrics.Meter(), s.config.App.Name)
		if err != nil {
			return fmt.Errorf("create gRPC metrics recorder: %w", err)
		}
		tracingOptions = nil // Use the providers installed at startup.
	}
	l, err := server.ListenTCP(s.Addr())
	if err != nil {
		return err
	}
	s.bound = l.Addr().String()
	handler := otelgrpc.NewServerHandler(tracingOptions...)
	opts := []rpc.ServerOption{
		rpc.WithAddress(s.bound),
		rpc.WithLogger(rpcLog),
		rpc.WithSanitizeErrors(isProd),
		rpc.WithGRPCOptions(grpc.StatsHandler(handler)),
		rpc.WithServerKeepalive(
			keepalive.EnforcementPolicy{
				MinTime:             20 * time.Second,
				PermitWithoutStream: true,
			},
			keepalive.ServerParameters{
				MaxConnectionIdle:     5 * time.Minute,
				MaxConnectionAge:      30 * time.Minute,
				MaxConnectionAgeGrace: 30 * time.Second,
				Time:                  60 * time.Second,
				Timeout:               20 * time.Second,
			},
		),
	}
	if recorder != nil {
		opts = append(opts, rpc.WithMetrics(recorder))
	}
	s.transport, err = rpc.NewServer(opts...)
	if err != nil {
		return errors.Join(err, l.Close())
	}
	s.services, err = s.handlers.Bind(s.transport)
	if err != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return errors.Join(err, l.Close(), s.transport.Shutdown(ctx))
	}
	s.serving = server.Serve(l, s.transport.ServeListener)
	return nil
}

// Drain 幂等触发 gRPC 健康检查 NOT_SERVING，在不中断在途 RPC 的前提下提前摘流。
func (s *Server) Drain(ctx context.Context) error {
	if s.transport == nil {
		return nil
	}
	return s.transport.Drain(ctx)
}

func (s *Server) Stop(ctx context.Context) error {
	if s.transport == nil {
		return nil
	}
	return s.transport.Shutdown(ctx)
}

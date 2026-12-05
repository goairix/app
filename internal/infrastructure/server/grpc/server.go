package grpc

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/goairix/rpc"
	rpcConfig "github.com/goairix/rpc/config"
	rpcLogger "github.com/goairix/rpc/logger"
	"github.com/goairix/rpc/metadata"
	"github.com/goairix/rpc/metrics"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel"
	"google.golang.org/grpc"

	"github.com/goairix/app/internal/infrastructure/config"
	telemetryMetrics "github.com/goairix/app/internal/infrastructure/pkg/telemetry/metrics"
	"github.com/goairix/app/internal/infrastructure/server"
	services "github.com/goairix/app/internal/interfaces/grpc"
)

// Server owns local gRPC transport and the metadata of the handlers bound to it.
type Server struct {
	config    *config.Config
	handlers  *services.ServiceRegistry
	transport rpc.LocalServer
	services  []metadata.ServiceRegisterMetadata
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
func (s *Server) Services() []metadata.ServiceRegisterMetadata { return s.services }

// Serving reports readiness and the final Serve result.
func (s *Server) Serving() *server.Serving { return s.serving }

func (s *Server) Addr() string {
	if s.bound != "" {
		return s.bound
	}
	return server.ListenAddress(s.config.Server.GRPC.Host, s.config.Server.GRPC.Port)
}

func (s *Server) Start() error {
	rpcLogger.Init(s.config.App.Environment == config.Prod)
	var opts []rpc.ServerOption
	if s.config.Monitor.IsEnabled() {
		if err := metrics.SetMeter(telemetryMetrics.Meter(), s.config.App.Name); err != nil {
			return fmt.Errorf("set gRPC meter: %w", err)
		}
		handler := otelgrpc.NewServerHandler(otelgrpc.WithTracerProvider(otel.GetTracerProvider()))
		opts = append(opts, rpc.WithServerGrpcServerOption(grpc.StatsHandler(handler)))
	}
	l, err := server.ListenTCP(s.Addr())
	if err != nil {
		return err
	}
	s.bound = l.Addr().String()
	s.transport = rpc.NewLocalServer(&rpcConfig.ServerConfig{ServiceAddr: s.bound}, opts...)
	s.services, err = s.handlers.Bind(s.transport)
	if err != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return errors.Join(err, l.Close(), s.transport.Shutdown(ctx))
	}
	s.serving = server.Serve(l, s.transport.ServeListener)
	return nil
}

func (s *Server) Stop(ctx context.Context) error { return s.transport.Shutdown(ctx) }

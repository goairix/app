package grpc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/goairix/rpc"
	rpcConfig "github.com/goairix/rpc/config"
	rpcLogger "github.com/goairix/rpc/logger"
	"github.com/goairix/rpc/metrics"
	"github.com/goairix/rpc/naming/etcd"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel"
	"google.golang.org/grpc"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/helper"
	telemetryMetrics "github.com/goairix/app/internal/infrastructure/pkg/telemetry/metrics"
	GRPC "github.com/goairix/app/internal/interfaces/grpc"
)

// Server gRPC服务
type Server struct {
	ctx       context.Context
	config    *config.Config
	registry  *GRPC.ServiceRegistry
	rpcServer rpc.Server
	serveErr  chan error
}

// NewServer 创建gRPC服务
func NewServer(ctx context.Context, config *config.Config, serviceRegistry *GRPC.ServiceRegistry) *Server {
	return &Server{
		ctx:      ctx,
		config:   config,
		registry: serviceRegistry,
	}
}

// Server 获取gRPC服务器
func (s *Server) Server() rpc.Server {
	return s.rpcServer
}

func (s *Server) IsEnabled() bool {
	return s.config.Server.GRPC.Enabled
}

func (s *Server) Name() string {
	return "gRPC"
}

// Start 启动gRPC服务
func (s *Server) Start() error {
	opts := []etcd.RegistryOption{
		etcd.WithRegistryLease(10),
		etcd.WithRegistryEtcdDialTimeout(5 * time.Second),
	}
	if s.config.Etcd.GRPC.Username != "" {
		opts = append(opts, etcd.WithRegistryEtcdAuth(s.config.Etcd.GRPC.Username, s.config.Etcd.GRPC.Password))
	}

	conf := &rpcConfig.ServerConfig{
		ServiceAddr: fmt.Sprintf("%s:%d", helper.GetLocalIp(), s.config.Server.GRPC.Port),
		EtcdConfig: rpcConfig.EtcdConfig{
			Endpoints:   strings.Split(s.config.Etcd.GRPC.Addr, ","),
			DialTimeout: 5,
			Namespace:   strings.Trim(s.config.Etcd.GRPC.KeyPrefix, "/"),
		},
	}
	rpcLogger.Init(s.config.App.Environment == config.Prod)

	// 设置 meter 到 RPC 框架
	err := metrics.SetMeter(telemetryMetrics.Meter(), s.config.App.Name)
	if err != nil {
		return fmt.Errorf("set gRPC meter: %w", err)
	}

	registry, err := etcd.NewEtcdRegistry(conf, opts...)
	if err != nil {
		return fmt.Errorf("connect gRPC registry: %w", err)
	}

	s.rpcServer = rpc.NewServer(
		conf,
		registry,
		rpc.WithServerGrpcServerOption(
			grpc.StatsHandler(otelgrpc.NewServerHandler(otelgrpc.WithTracerProvider(otel.GetTracerProvider()))),
		),
	)

	// 注册服务
	err = s.registry.RegisterGRPCService(s.rpcServer)
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), 5*time.Second)
		defer cancel()
		return errors.Join(fmt.Errorf("register gRPC service: %w", err), s.rpcServer.Shutdown(cleanup))
	}

	s.serveErr = make(chan error, 1)
	go func() { s.serveErr <- s.rpcServer.Serve() }()
	return nil
}

func (s *Server) ServeError() <-chan error { return s.serveErr }

// Addr 获取服务地址
func (s *Server) Addr() string {
	return fmt.Sprintf("%s:%d", s.config.Server.GRPC.Host, s.config.Server.GRPC.Port)
}

// Stop 停止gRPC服务
func (s *Server) Stop(ctx context.Context) error {
	return s.rpcServer.Shutdown(ctx)
}

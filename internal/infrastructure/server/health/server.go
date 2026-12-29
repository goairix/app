package health

import (
	"context"
	"fmt"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/lifecycle"
)

// Server 容器与 Kubernetes 探针健康检查服务，基于 lifecycle.ProbeServer 提供
// /startupz、/livez、/readyz、/health、/healthz 与本机 /-/drain 端点。
type Server struct {
	config *config.Config
	probe  *lifecycle.ProbeServer
}

// NewServer 创建健康检查探针服务，可选传入额外的就绪检查器。
func NewServer(cfg *config.Config, checkers ...lifecycle.ReadinessChecker) *Server {
	addr := fmt.Sprintf(":%d", cfg.Server.Health.Port)
	return &Server{
		config: cfg,
		probe:  lifecycle.NewProbeServer(addr, nil, checkers...),
	}
}

func (s *Server) IsEnabled() bool {
	return s.config.Server.Health.Enabled
}

func (s *Server) Name() string {
	return "Health"
}

// Addr 返回探针服务实际监听地址（启动前返回配置的回环地址）。
func (s *Server) Addr() string {
	if addr := s.probe.Addr(); addr != "" && addr[0] != ':' {
		return addr
	}
	return fmt.Sprintf("127.0.0.1:%d", s.config.Server.Health.Port)
}

// Probe 返回底层的 lifecycle.ProbeServer，供应用生命周期管理器统一接管状态机与 /-/drain 摘流。
func (s *Server) Probe() *lifecycle.ProbeServer {
	return s.probe
}

// MarkReady 将探针状态由 Starting 原子切换为 Ready。
func (s *Server) MarkReady() {
	s.probe.CompareAndSwapState(lifecycle.StateStarting, lifecycle.StateReady)
}

// State 返回探针当前所处的生命周期状态。
func (s *Server) State() lifecycle.State {
	return s.probe.State()
}

// Start 同步绑定端口并在后台提供探针 HTTP 服务。
func (s *Server) Start() error {
	return s.probe.Start()
}

// Stop 优雅关闭探针 HTTP 服务（幂等）。
func (s *Server) Stop(ctx context.Context) error {
	return s.probe.Shutdown(ctx)
}

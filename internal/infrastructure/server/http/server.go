package http

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/trace"
	"github.com/goairix/app/internal/infrastructure/server"
	httpInterfaces "github.com/goairix/app/internal/interfaces/http"
	"github.com/goairix/app/internal/interfaces/http/middleware"
	"github.com/goairix/app/internal/interfaces/http/router"
	"github.com/goairix/app/internal/interfaces/http/validator"
)

// Server HTTP服务
type Server struct {
	config          *config.Config
	engine          *gin.Engine
	handlerRegistry *httpInterfaces.HandlerRegistry
	httpServer      *http.Server
	serving         *server.Serving
}

// NewServer 创建HTTP服务
func NewServer(config *config.Config, handlerRegistry *httpInterfaces.HandlerRegistry) *Server {
	return &Server{
		config:          config,
		handlerRegistry: handlerRegistry,
	}
}

// Engine 获取gin引擎
func (s *Server) Engine() *gin.Engine {
	return s.engine
}

func (s *Server) IsEnabled() bool {
	return s.config.Server.HTTP.Enabled
}

// Addr 获取服务地址
func (s *Server) Addr() string {
	if s.httpServer != nil {
		return s.httpServer.Addr
	}
	return server.ListenAddress(s.config.Server.HTTP.Host, s.config.Server.HTTP.Port)
}

func (s *Server) Name() string {
	return "HTTP"
}

// Start 启动HTTP服务
func (s *Server) Start() error {
	// 设置gin模式
	if !s.config.App.Debug {
		gin.SetMode(gin.ReleaseMode)
	}

	// 初始化自动验证器
	validator.InitValidator()

	engine := gin.New()
	tp := trace.PropagationProvider()
	if s.config.Monitor.IsEnabled() {
		tp = otel.GetTracerProvider()
	}
	handler := middleware.TraceHandler(engine, tp, s.config.App.Name)
	engine.Use(middleware.Recovery())
	engine.Use(middleware.Logger())
	engine.Use(middleware.CORS())
	if s.config.Monitor.IsEnabled() {
		engine.Use(middleware.Metrics())
	}

	storage := &s.config.Storage
	if storage.Driver == "local" && storage.Local.StaticEnabled && (storage.Enabled == nil || *storage.Enabled) {
		engine.Static("/uploads", storage.Local.Root())
	}

	// 注册路由
	router.RegisterRouter(engine, s.handlerRegistry)

	listener, err := server.ListenTCP(s.Addr())
	if err != nil {
		return err
	}

	// 创建http服务器；IdleTimeout 回收空闲 Keep-Alive 连接，避免连接与协程长期滞留。
	s.engine = engine
	s.httpServer = &http.Server{
		Addr:              listener.Addr().String(),
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       90 * time.Second,
	}

	s.serving = server.Serve(listener, s.httpServer.Serve)
	return nil
}

// Serving reports readiness and the final Serve result to the application lifecycle.
func (s *Server) Serving() *server.Serving { return s.serving }

// Stop 停止HTTP服务
func (s *Server) Stop(ctx context.Context) error {
	if err := s.httpServer.Shutdown(ctx); err != nil {
		return errors.Join(err, s.httpServer.Close())
	}
	return nil
}

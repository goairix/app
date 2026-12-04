package http

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel"

	"github.com/goairix/app/internal/infrastructure/config"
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
	return net.JoinHostPort(s.config.Server.HTTP.Host, strconv.Itoa(s.config.Server.HTTP.Port))
}

func (s *Server) Name() string {
	return "HTTP"
}

// Start 启动HTTP服务
func (s *Server) Start() error {
	listener, err := net.Listen("tcp", s.Addr())
	if err != nil {
		return err
	}

	// 设置gin模式
	if !s.config.App.Debug {
		gin.SetMode(gin.ReleaseMode)
	}

	// 初始化自动验证器
	validator.InitValidator()

	engine := gin.New()
	engine.Use(middleware.Recovery())
	engine.Use(middleware.Logger())
	engine.Use(middleware.CORS())
	handler := middleware.TraceHandler(engine, otel.GetTracerProvider(), s.config.App.Name)
	engine.Use(middleware.Metrics())

	// 静态资源管理
	if s.config.Storage.Driver == "local" && s.config.Storage.Local.StaticEnabled {
		engine.Static("/uploads", "./uploads")
	}

	// 注册路由
	router.RegisterRouter(engine, s.handlerRegistry)

	// 创建http服务器
	s.engine = engine
	s.httpServer = &http.Server{
		Addr:              listener.Addr().String(),
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		if err := s.httpServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("serve http", "error", err)
		}
	}()
	return nil
}

// Stop 停止HTTP服务
func (s *Server) Stop(ctx context.Context) error {
	return s.httpServer.Shutdown(ctx)
}

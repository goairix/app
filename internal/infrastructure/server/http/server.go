package http

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	goairixfs "github.com/goairix/fs/v2"
	"github.com/goairix/fs/v2/driver/local"
	"go.opentelemetry.io/otel"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/storage"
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
	storage         *storage.Storage
	ownedStaticFS   goairixfs.FS
	httpServer      *http.Server
	serving         *server.Serving
}

// NewServer 创建HTTP服务。
// st 为可选的应用存储实例；开启本地静态服务时优先复用 st，避免重复打开沙箱句柄。
func NewServer(
	cfg *config.Config,
	handlerRegistry *httpInterfaces.HandlerRegistry,
	st *storage.Storage,
) *Server {
	return &Server{
		config:          cfg,
		handlerRegistry: handlerRegistry,
		storage:         st,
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

	if err := s.mountLocalStatic(engine); err != nil {
		return err
	}

	// 注册路由
	router.RegisterRouter(engine, s.handlerRegistry)

	listener, err := server.ListenTCP(s.Addr())
	if err != nil {
		s.closeOwnedStaticFS()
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

// mountLocalStatic 通过 fs/v2 的 ToIOFS 挂载本地静态文件服务：
// 基于 os.Root 沙箱自动隐藏 .fs/ 内部目录、防符号链接逃逸，并禁止列举目录且支持 HTTP 206 Range。
func (s *Server) mountLocalStatic(engine *gin.Engine) error {
	stCfg := &s.config.Storage
	if stCfg.Driver != "local" || !stCfg.Local.StaticEnabled || (stCfg.Enabled != nil && !*stCfg.Enabled) {
		return nil
	}

	var fsys goairixfs.FS
	if s.storage != nil && s.storage.FS() != nil {
		fsys = s.storage.FS()
	} else {
		drv, err := local.New(local.Config{
			RootPath: stCfg.Local.Root(),
			SubPath:  stCfg.SubPath,
		})
		if err != nil {
			return err
		}
		s.ownedStaticFS = drv
		fsys = drv
	}

	engine.StaticFS("/uploads", noDirListingFS{base: http.FS(goairixfs.ToIOFS(context.Background(), fsys))})
	return nil
}

func (s *Server) closeOwnedStaticFS() {
	if s.ownedStaticFS != nil {
		_ = s.ownedStaticFS.Close()
		s.ownedStaticFS = nil
	}
}

// noDirListingFS 禁止 HTTP 静态服务返回目录清单，仅允许访问普通文件。
type noDirListingFS struct {
	base http.FileSystem
}

func (f noDirListingFS) Open(name string) (http.File, error) {
	file, err := f.base.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if info.IsDir() {
		_ = file.Close()
		return nil, fs.ErrNotExist
	}
	return file, nil
}

// Serving reports readiness and the final Serve result to the application lifecycle.
func (s *Server) Serving() *server.Serving { return s.serving }

// Stop 停止HTTP服务
func (s *Server) Stop(ctx context.Context) error {
	defer s.closeOwnedStaticFS()
	if err := s.httpServer.Shutdown(ctx); err != nil {
		return errors.Join(err, s.httpServer.Close())
	}
	return nil
}

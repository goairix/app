package di

import (
	"context"
	stderrors "errors"
	"time"

	"go.uber.org/zap"

	diEvent "github.com/goairix/app/internal/di/event"
	"github.com/goairix/app/internal/di/provider"
	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/event"
	"github.com/goairix/app/internal/infrastructure/persistence/transactions"
	"github.com/goairix/app/internal/infrastructure/pkg/db"
	"github.com/goairix/app/internal/infrastructure/pkg/errors"
	appmq "github.com/goairix/app/internal/infrastructure/pkg/mq"
	"github.com/goairix/app/internal/infrastructure/pkg/redis"
	"github.com/goairix/app/internal/infrastructure/pkg/storage"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry"
	eventServer "github.com/goairix/app/internal/infrastructure/server/event"
	"github.com/goairix/app/internal/infrastructure/server/grpc"
	"github.com/goairix/app/internal/infrastructure/server/health"
	"github.com/goairix/app/internal/infrastructure/server/http"
	"github.com/goairix/app/internal/infrastructure/server/websocket"
	GRPC "github.com/goairix/app/internal/interfaces/grpc"
	HTTP "github.com/goairix/app/internal/interfaces/http"
	webSocket "github.com/goairix/app/internal/interfaces/websocket"
)

// App 应用程序
type App struct {
	Config               *config.Config
	configResult         *config.LoadResult
	Monitor              *telemetry.Monitor
	Logger               *zap.Logger
	TxManager            transactions.TransactionManager
	RedisClient          redis.Client
	MessageQueue         *appmq.Client
	Storage              *storage.Storage
	HandlerRegistry      *HTTP.HandlerRegistry
	WebSocketRegistry    *webSocket.WebSocket
	EventHandlerRegistry *diEvent.HandlerRegistry
	GRPCServiceRegistry  *GRPC.ServiceRegistry
	HTTPServer           *http.Server
	GRPCServer           *grpc.Server
	WSServer             *websocket.Server
	HealthServer         *health.Server
	EventBus             event.Bus
	EventConsumer        *event.ConsumerService
	EventServer          *eventServer.Server
}

// InitApp owns the configuration connection and telemetry during startup.
func InitApp(ctx context.Context) (*App, error) {
	result, err := provider.ProvideConfig()
	if err != nil {
		return nil, err
	}
	monitor, err := telemetry.InitMonitor(ctx, result.Config)
	if err != nil {
		return nil, stderrors.Join(err, result.Close())
	}
	app, err := initApp(ctx, result, monitor)
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return nil, stderrors.Join(err, monitor.Shutdown(cleanup), result.Close())
	}
	return app, nil
}

// NewApp 创建应用程序
func NewApp(
	cfg *config.Config,
	loadResult *config.LoadResult,
	monitor *telemetry.Monitor,
	logger *zap.Logger,
	txManager transactions.TransactionManager,
	redisClient redis.Client,
	messageQueue *appmq.Client,
	storage *storage.Storage,
	handlerRegistry *HTTP.HandlerRegistry,
	webSocketRegistry *webSocket.WebSocket,
	eventHandlerRegistry *diEvent.HandlerRegistry,
	gRPCServiceRegistry *GRPC.ServiceRegistry,
	httpServer *http.Server,
	grpcServer *grpc.Server,
	wsServer *websocket.Server,
	healthServer *health.Server,
	eventBus event.Bus,
	eventConsumer *event.ConsumerService,
	eventServer *eventServer.Server,
) *App {
	return &App{
		Config:               cfg,
		configResult:         loadResult,
		Monitor:              monitor,
		Logger:               logger,
		TxManager:            txManager,
		RedisClient:          redisClient,
		MessageQueue:         messageQueue,
		Storage:              storage,
		HandlerRegistry:      handlerRegistry,
		WebSocketRegistry:    webSocketRegistry,
		EventHandlerRegistry: eventHandlerRegistry,
		GRPCServiceRegistry:  gRPCServiceRegistry,
		HTTPServer:           httpServer,
		GRPCServer:           grpcServer,
		WSServer:             wsServer,
		HealthServer:         healthServer,
		EventBus:             eventBus,
		EventConsumer:        eventConsumer,
		EventServer:          eventServer,
	}
}

// StartConfigWatcher 启动配置中心热更新监听。
func (app *App) StartConfigWatcher(ctx context.Context) error {
	if app.configResult == nil {
		return nil
	}
	return app.configResult.Watch(ctx, config.Publish)
}

// CloseResources 关闭配置监听和业务依赖。
func (app *App) CloseResources(ctx context.Context) error {
	var watchErr error
	if app.configResult != nil {
		watchErr = app.configResult.Close()
	}
	resourceErr := errors.NewPipelineWithContext(ctx).Then(db.Close, redis.Close).Then(func() error {
		return app.MessageQueue.Close(ctx)
	}).ExecuteParallel()
	return stderrors.Join(watchErr, resourceErr)
}

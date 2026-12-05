package di

import (
	"github.com/google/wire"

	diEvent "github.com/goairix/app/internal/di/event"
	"github.com/goairix/app/internal/di/provider"
	"github.com/goairix/app/internal/infrastructure/persistence/repository/user"
	eventServer "github.com/goairix/app/internal/infrastructure/server/event"
	grpcServer "github.com/goairix/app/internal/infrastructure/server/grpc"
	wsServer "github.com/goairix/app/internal/infrastructure/server/websocket"
	"github.com/goairix/app/internal/interfaces/grpc"
	"github.com/goairix/app/internal/interfaces/websocket"
)

// InfrastructureSet 装配进程共用的连接、存储和日志。
var InfrastructureSet = wire.NewSet(
	provideLogger,
	provideDatabase,
	provideRedis,
	provideQueue,
	provideStorage,
	provideGRPCClients,
)

// PortSet 将已打开的资源适配为业务入口使用的端口。
var PortSet = wire.NewSet(
	provider.ProvideFileStoragePort,
	provider.ProvideFilePolicyPort,
	provider.ProvideEventBus,
	provider.ProvideEventPublisherPort,
	provider.ProvideTransactionManagerPort,
)

// ServerSet 按协议聚合监听器、注册表及其 provider。
var ServerSet = wire.NewSet(
	provideHTTPRoutes,
	provideHTTPServer,
	provideHealthServer,
	grpc.NewServiceRegistry,
	grpcServer.NewServer,
	user.NewAccountStatusReader,
	provider.ProvideWebSocketVerifier,
	websocket.NewWebSocket,
	wsServer.NewServer,
	provider.ProvideEventConsumerService,
	diEvent.NewHandlerRegistry,
	eventServer.NewEventServer,
	wire.Struct(new(eventEntry), "*"),
)

// EntrySet 为已启用的入口复用 App 持有的连接和各模块的 provider。
var EntrySet = wire.NewSet(
	wire.FieldsOf(new(*App), "Config", "TxManager", "Storage", "RedisCache", "MessageQueue", "Logger", "lifetime", "speechTokens"),
	ModulesSet, ServerSet, PortSet,
)

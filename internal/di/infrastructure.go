package di

import (
	"github.com/google/wire"

	diEvent "github.com/goairix/app/internal/di/event"
	"github.com/goairix/app/internal/di/provider"
	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/event"
	"github.com/goairix/app/internal/infrastructure/pkg/cache"
	"github.com/goairix/app/internal/infrastructure/pkg/redis"
	eventServer "github.com/goairix/app/internal/infrastructure/server/event"
	grpcServer "github.com/goairix/app/internal/infrastructure/server/grpc"
	wsServer "github.com/goairix/app/internal/infrastructure/server/websocket"
	"github.com/goairix/app/internal/interfaces/grpc"
	"github.com/goairix/app/internal/interfaces/http"
	"github.com/goairix/app/internal/interfaces/websocket"
)

// InfrastructureSet 装配进程共用的连接、存储和日志。
var InfrastructureSet = wire.NewSet(
	requiredComponents,
	provideLogger,
	provideProfileCache,
	wire.FieldsOf(new(redisRoles), "cache"),
	provideDatabase,
	provideRedis,
	provideQueue,
	provideStorage,
	provideGRPCClients,
)

// ServerSet 按协议聚合监听器、注册表及其 provider。
var ServerSet = wire.NewSet(
	http.NewHandlerRegistry,
	provideHTTPServer,
	provideHealthServer,
	grpc.NewServiceRegistry,
	provideGRPCServer,
	provideSpeechCache,
	provideWebSocketServer,
	provider.ProvideEventConsumerService,
	diEvent.NewHandlerRegistry,
	provideEventServer,
)

func provideGRPCServer(cfg *config.Config, registry *grpc.ServiceRegistry) *grpcServer.Server {
	if !cfg.Server.GRPC.Enabled {
		return nil
	}
	return grpcServer.NewServer(cfg, registry)
}

func provideWebSocketServer(cfg *config.Config, auth *websocket.WebSocket, tokens cache.Cache) *wsServer.Server {
	if !cfg.Server.WebSocket.Enabled {
		return nil
	}
	return wsServer.NewServer(cfg, auth, tokens)
}

// provideSpeechCache shares the Redis cache connection only when the speech adapter requests it.
func provideSpeechCache(cfg *config.Config, client redis.Client) cache.Cache {
	if !cfg.Server.WebSocket.Enabled || cfg.ThirdParty.TTS.SpeechProvider != "aliyun" {
		return nil
	}
	if cfg.Cache.Driver == "redis" {
		return cache.NewRedisWithClient(client, "")
	}
	return cache.NewMemoryCache()
}

func provideEventServer(
	cfg *config.Config,
	consumer *event.ConsumerService,
	registry *diEvent.HandlerRegistry,
) *eventServer.Server {
	if !cfg.Server.Event.Enabled {
		return nil
	}
	return eventServer.NewEventServer(cfg, consumer, registry)
}

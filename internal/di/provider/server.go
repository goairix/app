package provider

import (
	"go.uber.org/zap"

	"github.com/goairix/app/internal/application/passport/service"
	"github.com/goairix/app/internal/domain/permission/repository"
	"github.com/goairix/app/internal/infrastructure/event"
	"github.com/goairix/app/internal/infrastructure/persistence/repository/user"
	"github.com/goairix/app/internal/infrastructure/pkg/mq"
	"github.com/goairix/app/internal/interfaces/websocket"
)

// ProvideWebSocketVerifier 仅注入握手鉴权所需的账号状态查询。
func ProvideWebSocketVerifier(users *user.AccountStatusReader, admins repository.AdminRepository) websocket.TokenVerifier {
	return service.NewTokenVerifier(users, admins)
}

// ProvideEventConsumerService 复用当前应用已经打开的消息队列。
func ProvideEventConsumerService(queue *mq.Client, logger *zap.Logger) *event.ConsumerService {
	return event.NewEventConsumerService(queue, logger)
}

package provider

import (
	"go.uber.org/zap"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/event"
	"github.com/goairix/app/internal/infrastructure/pkg/mq"
)

// ProvideEventConsumerService 复用当前应用已经打开的消息队列。
func ProvideEventConsumerService(cfg *config.Config, queue *mq.Client, logger *zap.Logger) *event.ConsumerService {
	if !cfg.Server.Event.Enabled || queue == nil {
		return nil
	}
	return event.NewEventConsumerService(queue, logger)
}

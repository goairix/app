package provider

import (
	"context"
	"log/slog"

	"go.uber.org/zap"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/event"
	"github.com/goairix/app/internal/infrastructure/persistence/transactions"
	"github.com/goairix/app/internal/infrastructure/pkg/db"
	"github.com/goairix/app/internal/infrastructure/pkg/logger"
	"github.com/goairix/app/internal/infrastructure/pkg/mq"
)

// ProvideConfig 提供配置
func ProvideConfig() (*config.LoadResult, error) {
	result, err := config.Load("configs/config.yaml")
	if err != nil {
		return nil, err
	}
	if result.Source != "local" {
		slog.Info(
			"配置已从配置中心加载",
			"source",
			result.Source,
			"path",
			result.SourcePath,
		)
	}
	return result, nil
}

// ProvideLogger 提供日志
func ProvideLogger(ctx context.Context, cfg *config.Config) (*zap.Logger, func() error, error) {
	closeLog, err := logger.InitLogger(cfg)
	if err != nil {
		return nil, nil, err
	}
	logger.Info(ctx, "应用初始化中...")
	return logger.ZapLogger(), closeLog, nil
}

// ProvideDB creates a connection pool owned by this application. Migration is a separate startup task.
func ProvideDB(ctx context.Context, cfg *config.Config) (transactions.TransactionManager, func() error, error) {
	dbh, err := db.Initialize(ctx, cfg)
	if err != nil {
		return nil, nil, err
	}
	pool, err := dbh.DB()
	if err != nil {
		return nil, nil, err
	}
	return transactions.NewGormTransactionManager(dbh), pool.Close, nil
}

// ProvideMessageQueue 提供消息队列
func ProvideMessageQueue(ctx context.Context, cfg *config.Config) (*mq.Client, error) {
	return mq.Init(ctx, cfg)
}

// ProvideEventBus 提供事件总线
func ProvideEventBus(mq *mq.Client) event.Bus {
	return event.NewMQEventBus(mq)
}

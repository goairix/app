//go:build wireinject

package di

import (
	"github.com/goairix/app/internal/application/passport/service"
	"github.com/goairix/app/internal/di/modules"
	"github.com/goairix/app/internal/di/provider"
	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/event"
	"github.com/goairix/app/internal/infrastructure/persistence/cache/contracts"
	"github.com/goairix/app/internal/infrastructure/persistence/transactions"
	"github.com/goairix/app/internal/infrastructure/pkg/storage"
	"github.com/goairix/app/internal/interfaces/grpc"
	"github.com/goairix/app/internal/interfaces/http/handler/file"
	"github.com/goairix/app/internal/interfaces/http/handler/passport"
	"github.com/google/wire"
)

// Each injector constructs one business entry from resources owned by App.
func wirePassport(tm transactions.TransactionManager, st *storage.Storage, cache contracts.Cache, wechat service.WeChatLogin) *passport.Handler {
	panic(wire.Build(modules.PassportModuleSet))
}
func wireUpload(cfg *config.Config, tm transactions.TransactionManager, st *storage.Storage, bus event.Bus) *file.UploaderHandler {
	panic(wire.Build(modules.FileModuleSet, provider.ProvideFileStoragePort, provider.ProvideFilePolicyPort, provider.ProvideEventPublisherPort, provider.ProvideTransactionManagerPort))
}
func wireFileGRPC(tm transactions.TransactionManager, st *storage.Storage) *grpc.ServiceRegistry {
	panic(wire.Build(modules.FileModuleSet, grpc.NewServiceRegistry))
}

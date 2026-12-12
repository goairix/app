package provider

import (
	domainFilePort "github.com/goairix/app/internal/domain/file/port"
	domainSharedPort "github.com/goairix/app/internal/domain/shared/port"
	"github.com/goairix/app/internal/infrastructure/adapter/file"
	sharedAdapter "github.com/goairix/app/internal/infrastructure/adapter/shared"
	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/event"
	"github.com/goairix/app/internal/infrastructure/persistence/transactions"
	"github.com/goairix/app/internal/infrastructure/pkg/storage"
)

// ProvideFileStorageAdapter 创建共享的文件存储适配器实例。
func ProvideFileStorageAdapter(st *storage.Storage) *file.StorageAdapter {
	return file.NewFileStorageAdapter(st)
}

// ProvideFileStoragePort 提供文件存储核心端口。
func ProvideFileStoragePort(adapter *file.StorageAdapter) domainFilePort.FileStorage {
	return adapter
}

// ProvideDirectUploadStoragePort 提供客户端直传存储端口。
func ProvideDirectUploadStoragePort(adapter *file.StorageAdapter) domainFilePort.DirectUploadStorage {
	return adapter
}

// ProvideFilePolicyPort 提供端口适配器：文件策略。
func ProvideFilePolicyPort(_ *config.Config) domainFilePort.FilePolicy {
	return file.NewFilePolicyAdapter()
}

// ProvideEventPublisherPort 提供端口适配器：事件发布
func ProvideEventPublisherPort(bus event.Bus) domainSharedPort.EventPublisher {
	return sharedAdapter.NewEventPublisherAdapter(bus)
}

// ProvideTransactionManagerPort 提供端口适配器：事务管理
func ProvideTransactionManagerPort(tx transactions.TransactionManager) domainSharedPort.TransactionManager {
	return sharedAdapter.NewTransactionManagerAdapter(tx)
}

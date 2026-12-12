package modules

import (
	"github.com/google/wire"

	fileDecorator "github.com/goairix/app/internal/application/file/decorator"
	"github.com/goairix/app/internal/application/file/event/handler"
	fileApplicationService "github.com/goairix/app/internal/application/file/service"
	"github.com/goairix/app/internal/di/provider"
	fileRepository "github.com/goairix/app/internal/infrastructure/persistence/repository/file"
	fileGRPCService "github.com/goairix/app/internal/interfaces/grpc/service"
	"github.com/goairix/app/internal/interfaces/http/handler/file"
)

// FileModuleSet 文件模块依赖注入聚合
var FileModuleSet = wire.NewSet(
	// 文件上传所需的存储、直传、策略、事务和事件端口
	provider.ProvideFileStorageAdapter,
	provider.ProvideFileStoragePort,
	provider.ProvideDirectUploadStoragePort,
	provider.ProvideFilePolicyPort,
	provider.ProvideEventBus,
	provider.ProvideEventPublisherPort,
	provider.ProvideTransactionManagerPort,

	// 仓储层
	fileRepository.NewFileRepository,
	fileRepository.NewUploaderRepository,
	fileRepository.NewDirectUploadRepository,

	// 领域层
	fileDecorator.NewFileDomainServiceWithTracing,
	fileDecorator.NewUploaderDomainServiceWithTracing,

	// 应用层
	fileApplicationService.NewFileApplicationService,
	fileApplicationService.NewUploaderApplicationService,

	// 事件处理层
	handler.NewFileUploadedHandler,

	// grpc接口层
	fileGRPCService.NewFileService,

	// http接口层
	file.NewFileHandler,
	file.NewUploaderHandler,
)

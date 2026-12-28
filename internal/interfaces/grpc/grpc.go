package grpc

import (
	"github.com/goairix/rpc"
	"github.com/goairix/rpc/naming"

	commonv1 "github.com/goairix/app/api/generated/go/proto/common/v1"
	v1 "github.com/goairix/app/api/generated/go/proto/file/v1"
	"github.com/goairix/app/internal/interfaces/grpc/service"
)

// ServiceRegistry grpc服务注册表
type ServiceRegistry struct {
	fileService *service.FileService
}

func NewServiceRegistry(fileService *service.FileService) *ServiceRegistry {
	return &ServiceRegistry{
		fileService: fileService,
	}
}

// Bind attaches handlers locally and returns their independent discovery names and metadata.
func (registry *ServiceRegistry) Bind(srv rpc.Server) ([]naming.Instance, error) {
	meta := registry.fileService.RegisterMetadata()
	if err := rpc.RegisterService[v1.FileServiceServer](
		srv,
		v1.RegisterFileServiceServer,
		registry.fileService,
		rpc.WithServiceName(meta.ServiceName),
		rpc.WithServiceVersion(meta.Version),
		rpc.WithServiceEnv(meta.Env),
		rpc.WithServiceWeight(meta.Weight),
		rpc.WithServiceTags(meta.Tags...),
		rpc.WithServiceMetadata(meta.Metadata),
	); err != nil {
		return nil, err
	}
	if err := rpc.RegisterService[commonv1.MetadataServiceServer](
		srv,
		commonv1.RegisterMetadataServiceServer,
		registry.fileService,
	); err != nil {
		return nil, err
	}
	return []naming.Instance{meta}, nil
}

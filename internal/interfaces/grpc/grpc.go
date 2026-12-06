package grpc

import (
	"github.com/goairix/rpc"
	"github.com/goairix/rpc/metadata"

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
func (registry *ServiceRegistry) Bind(srv rpc.LocalServer) ([]metadata.ServiceRegisterMetadata, error) {
	if err := srv.Bind(registry.fileService, v1.RegisterFileServiceServer); err != nil {
		return nil, err
	}
	if err := srv.Bind(registry.fileService, commonv1.RegisterMetadataServiceServer); err != nil {
		return nil, err
	}
	return []metadata.ServiceRegisterMetadata{registry.fileService.RegisterMetadata()}, nil
}

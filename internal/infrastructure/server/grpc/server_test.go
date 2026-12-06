package grpc

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	grpcHealth "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/protobuf/proto"

	commonv1 "github.com/goairix/app/api/generated/go/proto/common/v1"
	filev1 "github.com/goairix/app/api/generated/go/proto/file/v1"
	"github.com/goairix/app/internal/infrastructure/config"
	services "github.com/goairix/app/internal/interfaces/grpc"
	"github.com/goairix/app/internal/interfaces/grpc/service"
)

func TestDisabledMonitorServesGRPCWithoutMeter(t *testing.T) {
	cfg := &config.Config{Monitor: config.Monitor{Enabled: new(false)}}
	cfg.Server.GRPC.Host = "127.0.0.1"
	prev := config.Current()
	config.Publish(cfg)
	t.Cleanup(func() { config.Publish(prev) })
	s := NewServer(cfg, services.NewServiceRegistry(service.NewFileService(nil)))
	require.NoError(t, s.Start())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		require.NoError(t, s.Stop(ctx))
	})

	conn, err := grpc.NewClient(s.Addr(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()
	response, err := grpcHealth.NewHealthClient(conn).Check(t.Context(), &grpcHealth.HealthCheckRequest{})
	require.NoError(t, err)
	require.Equal(t, grpcHealth.HealthCheckResponse_SERVING, response.Status)

	req := &commonv1.MetadataRequest{}
	file, err := filev1.NewFileServiceClient(conn).Metadata(t.Context(), req)
	require.NoError(t, err)
	common, err := commonv1.NewMetadataServiceClient(conn).Metadata(t.Context(), req)
	require.NoError(t, err)
	require.True(t, proto.Equal(file, common))
	require.Len(t, s.Services(), 1)
	require.Equal(t, "file.FileService", common.GetMetadata().GetServiceName())
	require.Equal(t, s.Services()[0].ServiceName, common.GetMetadata().GetServiceName())
}

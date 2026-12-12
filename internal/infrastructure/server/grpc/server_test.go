package grpc

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	grpcHealth "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"

	commonv1 "github.com/goairix/app/api/generated/go/proto/common/v1"
	filev1 "github.com/goairix/app/api/generated/go/proto/file/v1"
	"github.com/goairix/app/internal/application/file/dto/response"
	fileAppSvc "github.com/goairix/app/internal/application/file/service"
	"github.com/goairix/app/internal/infrastructure/config"
	services "github.com/goairix/app/internal/interfaces/grpc"
	"github.com/goairix/app/internal/interfaces/grpc/service"
)

type captureFileTrace struct {
	fileAppSvc.FileApplicationService
	ch chan trace.SpanContext
}

func (capture captureFileTrace) FileInfo(ctx context.Context, _ string) (*response.FileResponse, error) {
	capture.ch <- trace.SpanContextFromContext(ctx)
	return &response.FileResponse{}, nil
}

func TestDisabledMonitorServesGRPCWithoutMeter(t *testing.T) {
	cfg := &config.Config{Monitor: config.Monitor{Enabled: new(false)}}
	cfg.Server.GRPC.Host = "127.0.0.1"
	prev := config.Current()
	config.Publish(cfg)
	t.Cleanup(func() { config.Publish(prev) })
	capture := make(chan trace.SpanContext, 1)
	s := NewServer(cfg, services.NewServiceRegistry(service.NewFileService(captureFileTrace{ch: capture})))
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

	files := filev1.NewFileServiceClient(conn)
	_, err = files.FileInfo(t.Context(), &filev1.FileInfoRequest{Id: "local"})
	require.NoError(t, err)
	require.True(t, (<-capture).IsValid())
	const traceID = "0123456789abcdef0123456789abcdef"
	ctx := metadata.AppendToOutgoingContext(t.Context(), "traceparent", "00-"+traceID+"-0123456789abcdef-01")
	_, err = files.FileInfo(ctx, &filev1.FileInfoRequest{Id: "remote"})
	require.NoError(t, err)
	require.Equal(t, traceID, (<-capture).TraceID().String())

	req := &commonv1.MetadataRequest{}
	file, err := files.Metadata(t.Context(), req)
	require.NoError(t, err)
	common, err := commonv1.NewMetadataServiceClient(conn).Metadata(t.Context(), req)
	require.NoError(t, err)
	require.True(t, proto.Equal(file, common))
	require.Len(t, s.Services(), 1)
	require.Equal(t, "file.FileService", common.GetMetadata().GetServiceName())
	require.Equal(t, s.Services()[0].ServiceName, common.GetMetadata().GetServiceName())
}

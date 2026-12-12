package decorator

import (
	"context"
	"io"

	fileModel "github.com/goairix/app/internal/domain/file/model"
	filePort "github.com/goairix/app/internal/domain/file/port"
	fileDomainSvc "github.com/goairix/app/internal/domain/file/service"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/trace"
)

// TracedUploaderDomainService 为文件上传领域服务附加链路追踪装饰器。
type TracedUploaderDomainService struct {
	inner    fileDomainSvc.UploaderDomainService
	baseSpan string
}

// NewTracedUploaderDomainService 创建带链路追踪的上传领域服务。
func NewTracedUploaderDomainService(inner fileDomainSvc.UploaderDomainService) fileDomainSvc.UploaderDomainService {
	return &TracedUploaderDomainService{
		inner:    inner,
		baseSpan: "application.file.domain.UploaderDomainService",
	}
}

func (t *TracedUploaderDomainService) UploadFile(
	ctx context.Context,
	input fileModel.UploadInput,
) (*fileModel.File, error) {
	spanCtx, span := trace.Tracer().Start(ctx, t.baseSpan+".UploadFile")
	defer span.End()
	return t.inner.UploadFile(spanCtx, input)
}

func (t *TracedUploaderDomainService) InitMultipartUpload(
	ctx context.Context,
	filename string,
	fileSize int64,
) (*fileModel.MultipartUpload, error) {
	spanCtx, span := trace.Tracer().Start(ctx, t.baseSpan+".InitMultipartUpload")
	defer span.End()
	return t.inner.InitMultipartUpload(spanCtx, filename, fileSize)
}

func (t *TracedUploaderDomainService) UploadPart(
	ctx context.Context,
	filePath string,
	uploadID string,
	partNumber int,
	body io.Reader,
	size int64,
) (*fileModel.Part, error) {
	spanCtx, span := trace.Tracer().Start(ctx, t.baseSpan+".UploadPart")
	defer span.End()
	return t.inner.UploadPart(spanCtx, filePath, uploadID, partNumber, body, size)
}

func (t *TracedUploaderDomainService) CompleteMultipartUpload(
	ctx context.Context,
	mu *fileModel.MultipartUpload,
	parts []fileModel.Part,
) (*fileModel.File, error) {
	spanCtx, span := trace.Tracer().Start(ctx, t.baseSpan+".CompleteMultipartUpload")
	defer span.End()
	return t.inner.CompleteMultipartUpload(spanCtx, mu, parts)
}

func (t *TracedUploaderDomainService) MultipartUploadStatus(
	ctx context.Context,
	mu *fileModel.MultipartUpload,
) ([]fileModel.Part, string, error) {
	spanCtx, span := trace.Tracer().Start(ctx, t.baseSpan+".MultipartUploadStatus")
	defer span.End()
	return t.inner.MultipartUploadStatus(spanCtx, mu)
}

func (t *TracedUploaderDomainService) PrepareDirectUpload(
	ctx context.Context,
	filename string,
	fileSize int64,
	mode fileModel.DirectUploadMode,
) (*fileModel.DirectUpload, error) {
	spanCtx, span := trace.Tracer().Start(ctx, t.baseSpan+".PrepareDirectUpload")
	defer span.End()
	return t.inner.PrepareDirectUpload(spanCtx, filename, fileSize, mode)
}

func (t *TracedUploaderDomainService) ValidateConfirmedDirectUpload(
	ctx context.Context,
	du *fileModel.DirectUpload,
	meta *filePort.ObjectMeta,
	header []byte,
) (*fileModel.File, error) {
	spanCtx, span := trace.Tracer().Start(ctx, t.baseSpan+".ValidateConfirmedDirectUpload")
	defer span.End()
	return t.inner.ValidateConfirmedDirectUpload(spanCtx, du, meta, header)
}

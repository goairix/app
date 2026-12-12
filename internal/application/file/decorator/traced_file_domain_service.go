package decorator

import (
	"context"

	"github.com/google/uuid"

	fileModel "github.com/goairix/app/internal/domain/file/model"
	fileDomainSvc "github.com/goairix/app/internal/domain/file/service"
	"github.com/goairix/app/internal/domain/file/valueobject"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/trace"
)

// TracedFileDomainService 为文件管理领域服务附加链路追踪装饰器。
type TracedFileDomainService struct {
	inner    fileDomainSvc.FileDomainService
	baseSpan string
}

// NewTracedFileDomainService 创建带链路追踪的文件领域服务。
func NewTracedFileDomainService(inner fileDomainSvc.FileDomainService) fileDomainSvc.FileDomainService {
	return &TracedFileDomainService{
		inner:    inner,
		baseSpan: "application.file.domain.FileDomainService",
	}
}

func (t *TracedFileDomainService) CheckFileNameAvailable(ctx context.Context, name string, excludeId uuid.UUID) error {
	spanCtx, span := trace.Tracer().Start(ctx, t.baseSpan+".CheckFileNameAvailable")
	defer span.End()
	return t.inner.CheckFileNameAvailable(spanCtx, name, excludeId)
}

func (t *TracedFileDomainService) Info(ctx context.Context, id uuid.UUID) (*fileModel.File, error) {
	spanCtx, span := trace.Tracer().Start(ctx, t.baseSpan+".Info")
	defer span.End()
	return t.inner.Info(spanCtx, id)
}

func (t *TracedFileDomainService) List(
	ctx context.Context,
	mediaType valueobject.MediaType,
	keyword string,
	orderBy string,
	orderType string,
	page int,
	pageSize int,
) ([]fileModel.File, int64, error) {
	spanCtx, span := trace.Tracer().Start(ctx, t.baseSpan+".List")
	defer span.End()
	return t.inner.List(spanCtx, mediaType, keyword, orderBy, orderType, page, pageSize)
}

func (t *TracedFileDomainService) Delete(ctx context.Context, id uuid.UUID, ids []uuid.UUID) ([]string, error) {
	spanCtx, span := trace.Tracer().Start(ctx, t.baseSpan+".Delete")
	defer span.End()
	return t.inner.Delete(spanCtx, id, ids)
}

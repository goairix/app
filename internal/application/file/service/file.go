package service

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/goairix/app/internal/application/file/dto/command"
	"github.com/goairix/app/internal/application/file/dto/response"
	fileErrors "github.com/goairix/app/internal/domain/file/errors"
	fileModel "github.com/goairix/app/internal/domain/file/model"
	filePort "github.com/goairix/app/internal/domain/file/port"
	"github.com/goairix/app/internal/domain/file/service"
	"github.com/goairix/app/internal/domain/file/valueobject"
	sharedErrors "github.com/goairix/app/internal/domain/shared/errors"
	sharedPort "github.com/goairix/app/internal/domain/shared/port"
	"github.com/goairix/app/internal/infrastructure/pkg/logger"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/trace"
)

// FileApplicationService 文件管理应用服务。
type FileApplicationService interface {
	// FileInfo 获取单个文件详情（包含逻辑 Path 与解析后的访问 URL）。
	FileInfo(ctx context.Context, id string) (*response.FileResponse, error)
	// List 分页查询文件列表。
	List(ctx context.Context, query command.FileListQuery) (*response.FileListResponse, error)
	// Delete 删除单个或多个文件记录，并在事务提交后清理底层存储对象。
	Delete(ctx context.Context, id string, ids []string) error
	// Download 按可选字节范围流式下载文件。调用方负责关闭返回结果中的 Body。
	Download(ctx context.Context, id string, byteRange *fileModel.ByteRange) (*response.FileDownloadResponse, error)
}

type fileApplicationService struct {
	baseTraceSpanName string
	fileDomainService service.FileDomainService
	txManager         sharedPort.TransactionManager
	storage           filePort.FileStorage
}

// NewFileApplicationService 创建文件管理应用服务。
func NewFileApplicationService(
	fileDomainService service.FileDomainService,
	txManager sharedPort.TransactionManager,
	storage filePort.FileStorage,
) FileApplicationService {
	return &fileApplicationService{
		baseTraceSpanName: "application.file.FileApplicationService",
		fileDomainService: fileDomainService,
		txManager:         txManager,
		storage:           storage,
	}
}

func resolveAccessURL(ctx context.Context, st filePort.FileStorage, filePath string) string {
	if st == nil || filePath == "" {
		return ""
	}
	u, err := st.AccessURL(ctx, filePath, 0)
	if err != nil {
		return ""
	}
	return u
}

func (svc *fileApplicationService) FileInfo(ctx context.Context, id string) (*response.FileResponse, error) {
	spanCtx, span := trace.Tracer().Start(ctx, svc.baseTraceSpanName+".FileInfo")
	defer span.End()

	fileID, err := uuid.Parse(id)
	if err != nil {
		logger.Warn(spanCtx, "文件ID格式错误", logger.ErrorField(err))
		return nil, sharedErrors.NewFileError("FILE_ID_INVALID", "文件ID格式错误", nil).Wrap(err)
	}

	info, err := svc.fileDomainService.Info(spanCtx, fileID)
	if err != nil {
		return nil, err
	}

	res := &response.FileResponse{}
	res.FromDomainModel(info, resolveAccessURL(spanCtx, svc.storage, info.Path))
	return res, nil
}

func (svc *fileApplicationService) List(
	ctx context.Context,
	query command.FileListQuery,
) (*response.FileListResponse, error) {
	spanCtx, span := trace.Tracer().Start(ctx, svc.baseTraceSpanName+".List")
	defer span.End()

	files, total, err := svc.fileDomainService.List(
		spanCtx,
		valueobject.MediaType(query.MediaType),
		query.Keyword,
		query.OrderBy,
		query.OrderType,
		query.Page,
		query.PageSize,
	)
	if err != nil {
		return nil, err
	}

	items := make([]response.FileResponse, len(files))
	for i := range files {
		items[i].FromDomainModel(&files[i], resolveAccessURL(spanCtx, svc.storage, files[i].Path))
	}

	return &response.FileListResponse{
		Total: total,
		Items: items,
	}, nil
}

func (svc *fileApplicationService) Delete(ctx context.Context, id string, ids []string) error {
	spanCtx, span := trace.Tracer().Start(ctx, svc.baseTraceSpanName+".Delete")
	defer span.End()

	var targetID uuid.UUID
	if id != "" {
		parsed, err := uuid.Parse(id)
		if err != nil {
			return sharedErrors.NewFileError("FILE_ID_INVALID", "文件ID格式错误", nil).Wrap(err)
		}
		targetID = parsed
	}

	targetIDs := make([]uuid.UUID, 0, len(ids))
	for _, raw := range ids {
		if raw == "" {
			continue
		}
		parsed, err := uuid.Parse(raw)
		if err != nil {
			return sharedErrors.NewFileError("FILE_ID_INVALID", "文件ID格式错误", nil).Wrap(err)
		}
		targetIDs = append(targetIDs, parsed)
	}

	if targetID == uuid.Nil && len(targetIDs) == 0 {
		return fileErrors.ErrFileIDEmpty
	}

	var paths []string
	err := svc.txManager.Transaction(spanCtx, func(txCtx context.Context) error {
		var derr error
		paths, derr = svc.fileDomainService.Delete(txCtx, targetID, targetIDs)
		return derr
	})
	if err != nil {
		return err
	}

	// 数据库事务提交后再执行物理对象清理，避免因 DB 回滚误删有效对象。
	if len(paths) > 0 && svc.storage != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(spanCtx), 10*time.Second)
		defer cancel()
		if delErr := svc.storage.DeleteBatch(cleanupCtx, paths); delErr != nil {
			logger.Warn(
				spanCtx,
				"删除文件后清理存储对象失败",
				logger.AddField("count", len(paths)),
				logger.ErrorField(delErr),
			)
		}
	}

	return nil
}

func (svc *fileApplicationService) Download(
	ctx context.Context,
	id string,
	byteRange *fileModel.ByteRange,
) (*response.FileDownloadResponse, error) {
	spanCtx, span := trace.Tracer().Start(ctx, svc.baseTraceSpanName+".Download")
	defer span.End()

	fileID, err := uuid.Parse(id)
	if err != nil {
		return nil, sharedErrors.NewFileError("FILE_ID_INVALID", "文件ID格式错误", nil).Wrap(err)
	}

	info, err := svc.fileDomainService.Info(spanCtx, fileID)
	if err != nil {
		return nil, err
	}

	totalSize := int64(info.Size)
	if totalSize == 0 {
		if meta, serr := svc.storage.Stat(spanCtx, info.Path); serr == nil && meta != nil {
			totalSize = meta.Size
		}
	}

	var (
		offset        int64
		contentLength = totalSize
		isPartial     bool
		effective     *fileModel.ByteRange
	)
	if byteRange != nil {
		// RFC 9110: 空资源（0 字节）不存在任何可满足的字节区间，统一返回 416。
		if totalSize == 0 {
			return nil, &fileErrors.InvalidRangeError{TotalSize: 0}
		}
		if byteRange.SuffixLength > 0 {
			if byteRange.SuffixLength >= totalSize {
				offset = 0
				contentLength = totalSize
			} else {
				offset = totalSize - byteRange.SuffixLength
				contentLength = byteRange.SuffixLength
			}
		} else {
			if byteRange.Offset < 0 || byteRange.Offset >= totalSize {
				return nil, &fileErrors.InvalidRangeError{TotalSize: totalSize}
			}
			offset = byteRange.Offset
			remaining := totalSize - offset
			if byteRange.Length < 0 || byteRange.Length > remaining {
				contentLength = remaining
			} else {
				contentLength = byteRange.Length
			}
		}
		isPartial = true
		effective = &fileModel.ByteRange{
			Offset: offset,
			Length: contentLength,
		}
	}

	body, err := svc.storage.Open(spanCtx, info.Path, effective)
	if err != nil {
		return nil, err
	}

	var fileRes response.FileResponse
	fileRes.FromDomainModel(info, resolveAccessURL(spanCtx, svc.storage, info.Path))

	return &response.FileDownloadResponse{
		File:          fileRes,
		Body:          body,
		ContentLength: contentLength,
		TotalSize:     totalSize,
		Offset:        offset,
		IsPartial:     isPartial,
	}, nil
}

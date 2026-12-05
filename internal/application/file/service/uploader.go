package service

import (
	"context"
	"errors"
	"mime/multipart"
	"path/filepath"
	"strings"
	"time"

	"github.com/goairix/app/internal/application/file/dto/command"
	"github.com/goairix/app/internal/application/file/dto/response"
	fileErrors "github.com/goairix/app/internal/domain/file/errors"
	fileEvent "github.com/goairix/app/internal/domain/file/event"
	fileModel "github.com/goairix/app/internal/domain/file/model"
	filePort "github.com/goairix/app/internal/domain/file/port"
	fileRepository "github.com/goairix/app/internal/domain/file/repository"
	"github.com/goairix/app/internal/domain/file/service"
	domainEvent "github.com/goairix/app/internal/domain/shared/event"
	sharedPort "github.com/goairix/app/internal/domain/shared/port"
	"github.com/goairix/app/internal/infrastructure/pkg/logger"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/trace"
)

// UploaderApplicationService 文件上传应用服务
type UploaderApplicationService interface {
	// CleanupExpiredMultipartUploads aborts inactive sessions before retiring their records.
	CleanupExpiredMultipartUploads(ctx context.Context) error
	// UploadFile 上传文件
	UploadFile(ctx context.Context, file *multipart.FileHeader) (*response.FileResponse, error)
	// InitMultipartUpload 初始化分片上传
	InitMultipartUpload(
		ctx context.Context,
		filename string,
		fileSize int64,
	) (*response.InitMultipartUploadResponse, error)
	// UploadPart 上传分片
	UploadPart(
		ctx context.Context,
		path string,
		uploadId string,
		partNumber int,
		fileHeader *multipart.FileHeader,
	) (*response.Part, error)
	// CompleteMultipartUpload 完成分片上传
	CompleteMultipartUpload(
		ctx context.Context,
		uploadId string,
		parts []command.Part,
	) (*response.FileResponse, error)
	// MultipartUploadStatus 查询分片上传状态
	MultipartUploadStatus(ctx context.Context, uploadId string) (*response.MultipartUploadStatusResponse, error)
}

// uploaderApplicationService 结构体
type uploaderApplicationService struct {
	baseTraceSpanName  string
	uploaderService    service.UploaderDomainService
	eventPublisher     sharedPort.EventPublisher
	txManager          sharedPort.TransactionManager
	fileRepository     fileRepository.FileRepository
	uploaderRepository fileRepository.UploaderRepository
	storage            filePort.FileStorage
}

func NewUploaderApplicationService(
	uploaderService service.UploaderDomainService,
	eventPublisher sharedPort.EventPublisher,
	txManager sharedPort.TransactionManager,
	fileRepository fileRepository.FileRepository,
	uploaderRepository fileRepository.UploaderRepository,
	storage filePort.FileStorage,
) UploaderApplicationService {
	return &uploaderApplicationService{
		baseTraceSpanName:  "application.file.UploaderApplicationService",
		uploaderService:    uploaderService,
		eventPublisher:     eventPublisher,
		txManager:          txManager,
		fileRepository:     fileRepository,
		uploaderRepository: uploaderRepository,
		storage:            storage,
	}
}

func (svc *uploaderApplicationService) UploadFile(
	ctx context.Context,
	file *multipart.FileHeader,
) (*response.FileResponse, error) {
	spanCtx, span := trace.Tracer().Start(ctx, svc.baseTraceSpanName+".UploadFile")
	defer span.End()

	f, err := svc.uploaderService.UploadFile(spanCtx, file)
	if err != nil {
		logger.Error(spanCtx, err.Error(), logger.ErrorField(err))
		return nil, err
	}

	// 持久化（事务）
	if err = svc.txManager.Transaction(spanCtx, func(txCtx context.Context) error {
		return svc.fileRepository.Save(txCtx, f)
	}); err != nil {
		logger.Error(spanCtx, "保存文件记录失败", logger.ErrorField(err))
		return nil, fileErrors.ErrFileRecordSaveFailed.Wrap(err)
	}

	f.Path = svc.storage.FullURL(spanCtx, f.Path)

	// 发布领域事件
	evt := fileEvent.NewFileUploadedEvent(f.ID, f.Name.String(), f.Path, f.Size)
	if err = svc.eventPublisher.Publish(spanCtx, domainEvent.DomainEvent[any]{
		Type:          evt.Type,
		AggregateID:   evt.AggregateID,
		AggregateName: evt.AggregateName,
		Payload:       evt.Payload,
	}); err != nil {
		logger.Warn(
			spanCtx,
			"发布文件上传事件失败",
			logger.ErrorField(err),
		)
	}

	fileRes := &response.FileResponse{}
	fileRes.FromDomainModel(f)

	return fileRes, nil
}

func (svc *uploaderApplicationService) InitMultipartUpload(
	ctx context.Context,
	filename string,
	fileSize int64,
) (*response.InitMultipartUploadResponse, error) {
	spanCtx, span := trace.Tracer().Start(ctx, svc.baseTraceSpanName+".InitMultipartUpload")
	defer span.End()

	uploadId, relPath, err := svc.uploaderService.InitMultipartUpload(spanCtx, filename, fileSize)
	if err != nil {
		logger.Error(spanCtx, err.Error(), logger.ErrorField(err))
		return nil, err
	}

	ext := strings.ToLower(filepath.Ext(filename))
	mimeType := svc.storage.TypeByExtension(filename)
	mu := fileModel.NewMultipartUpload(
		filename,
		relPath,
		uint64(fileSize),
		mimeType,
		ext,
		uploadId,
	)

	if err = svc.uploaderRepository.CreateMultipartUpload(spanCtx, mu); err != nil {
		// 入库前断开的请求也需要回滚，此时定时任务还查不到这次上传。
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(spanCtx), 5*time.Second)
		defer cancel()
		err = errors.Join(err, svc.storage.AbortMultipartUpload(cleanup, relPath, uploadId))
		logger.Error(
			spanCtx,
			"创建分片上传记录失败",
			logger.AddField("upload_id", uploadId),
			logger.AddField("path", relPath),
			logger.ErrorField(err),
		)
		return nil, fileErrors.ErrMultipartInitFailed.Wrap(err)
	}

	return &response.InitMultipartUploadResponse{
		UploadId: uploadId,
		Path:     svc.storage.FullURL(spanCtx, relPath),
	}, nil
}

func (svc *uploaderApplicationService) UploadPart(
	ctx context.Context,
	path string,
	uploadId string,
	partNumber int,
	fileHeader *multipart.FileHeader,
) (*response.Part, error) {
	spanCtx, span := trace.Tracer().Start(ctx, svc.baseTraceSpanName+".UploadPart")
	defer span.End()

	var part *fileModel.Part
	err := svc.withActiveUpload(spanCtx, uploadId, func(tx context.Context, mu *fileModel.MultipartUpload) error {
		var err error
		if path != mu.Path && svc.storage.RelativePath(tx, path) != mu.Path {
			return fileErrors.ErrMultipartUploadFailed
		}
		part, err = svc.uploaderService.UploadPart(
			tx,
			mu.Path,
			mu.UploadID,
			partNumber,
			fileHeader,
		)
		if err == nil {
			mu.Renew(time.Now())
		}
		return err
	})
	if err != nil {
		logger.Error(spanCtx, err.Error(), logger.ErrorField(err))
		return nil, err
	}

	return &response.Part{
		PartNumber: partNumber,
		ETag:       part.ETag,
		Size:       part.Size,
	}, nil
}

func (svc *uploaderApplicationService) CompleteMultipartUpload(
	ctx context.Context,
	uploadId string,
	parts []command.Part,
) (*response.FileResponse, error) {
	spanCtx, span := trace.Tracer().Start(ctx, svc.baseTraceSpanName+".CompleteMultipartUpload")
	defer span.End()

	var f *fileModel.File
	var completionErr error
	err := svc.withActiveUpload(spanCtx, uploadId, func(tx context.Context, mu *fileModel.MultipartUpload) error {
		f, completionErr = svc.uploaderService.CompleteMultipartUpload(
			tx,
			mu,
			command.PartList(parts).ToDomainModel(),
		)
		if completionErr != nil {
			// A partial abort must stay expired so the sweeper retries and clients cannot resume it.
			if abortErr := svc.storage.AbortMultipartUpload(tx, mu.Path, mu.UploadID); abortErr != nil {
				now := time.Now()
				mu.ExpiresAt = &now
				completionErr = errors.Join(completionErr, abortErr)
			} else {
				mu.Abort()
			}
			return nil
		}
		if err := svc.fileRepository.Save(tx, f); err != nil {
			return fileErrors.ErrMultipartCompleteFailed.Wrap(err)
		}
		mu.Complete()
		return nil
	})
	if err = errors.Join(completionErr, err); err != nil {
		logger.Error(spanCtx, "完成分片上传失败", logger.ErrorField(err))
		return nil, err
	}

	f.Path = svc.storage.FullURL(spanCtx, f.Path)

	evt := fileEvent.NewFileUploadedEvent(f.ID, f.Name.String(), f.Path, f.Size)
	if err = svc.eventPublisher.Publish(spanCtx, domainEvent.DomainEvent[any]{
		Type:          evt.Type,
		AggregateID:   evt.AggregateID,
		AggregateName: evt.AggregateName,
		Payload:       evt.Payload,
	}); err != nil {
		logger.Warn(
			spanCtx,
			"发布文件上传事件失败",
			logger.ErrorField(err),
		)
	}

	fileRes := &response.FileResponse{}
	fileRes.FromDomainModel(f)
	return fileRes, nil
}

func (svc *uploaderApplicationService) MultipartUploadStatus(
	ctx context.Context,
	uploadId string,
) (*response.MultipartUploadStatusResponse, error) {
	spanCtx, span := trace.Tracer().Start(ctx, svc.baseTraceSpanName+".MultipartUploadStatus")
	defer span.End()

	var parts []fileModel.Part
	var relPath string
	err := svc.withActiveUpload(spanCtx, uploadId, func(tx context.Context, mu *fileModel.MultipartUpload) error {
		var err error
		parts, relPath, err = svc.uploaderService.MultipartUploadStatus(tx, mu)
		if err == nil {
			mu.Renew(time.Now())
		}
		return err
	})
	if err != nil {
		logger.Error(spanCtx, err.Error(), logger.ErrorField(err))
		return nil, err
	}

	return &response.MultipartUploadStatusResponse{
		Parts: response.PartListFormDomainModel(parts),
		Path:  svc.storage.FullURL(spanCtx, relPath),
	}, nil
}

// withActiveUpload serializes storage calls with each other and the sweeper across instances.
func (svc *uploaderApplicationService) withActiveUpload(
	ctx context.Context,
	id string,
	fn func(context.Context, *fileModel.MultipartUpload) error,
) error {
	return svc.txManager.Transaction(ctx, func(tx context.Context) error {
		mu, err := svc.uploaderRepository.LockPendingMultipartUpload(tx, id, false)
		if err != nil {
			return err
		}
		if mu == nil || mu.Expired(time.Now()) {
			return fileErrors.ErrMultipartStatusFailed
		}
		if err := fn(tx, mu); err != nil {
			return err
		}
		return svc.uploaderRepository.SaveMultipartUploadState(tx, mu)
	})
}

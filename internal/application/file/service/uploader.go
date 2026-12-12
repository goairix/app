package service

import (
	"context"
	"errors"
	"io"
	"net/http"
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

// UploaderApplicationService 文件上传应用服务。
type UploaderApplicationService interface {
	// CleanupExpiredMultipartUploads aborts inactive sessions before retiring their records.
	CleanupExpiredMultipartUploads(ctx context.Context) error
	// CleanupExpiredDirectUploads removes expired unconfirmed direct upload objects and retires their records.
	CleanupExpiredDirectUploads(ctx context.Context) error
	// UploadFile 普通文件上传（协议无关输入，落库失败时自动补偿清理存储对象）。
	UploadFile(ctx context.Context, cmd command.UploadFileCommand) (*response.FileResponse, error)
	// InitMultipartUpload 初始化分片上传会话。
	InitMultipartUpload(
		ctx context.Context,
		filename string,
		fileSize int64,
	) (*response.InitMultipartUploadResponse, error)
	// UploadPart 上传单个分片（在数据库行锁之外执行存储 I/O，支持并发分片上传）。
	UploadPart(ctx context.Context, cmd command.UploadPartCommand) (*response.Part, error)
	// CompleteMultipartUpload 完成分片上传并入库。
	CompleteMultipartUpload(
		ctx context.Context,
		uploadID string,
		parts []command.Part,
	) (*response.FileResponse, error)
	// AbortMultipartUpload 主动取消分片上传并清理存储分片。
	AbortMultipartUpload(ctx context.Context, uploadID string) error
	// MultipartUploadStatus 查询分片上传状态。
	MultipartUploadStatus(ctx context.Context, uploadID string) (*response.MultipartUploadStatusResponse, error)
	// InitDirectUpload 签发客户端直传凭证（支持 PUT 预签名与 POST Policy 表单直传）。
	InitDirectUpload(
		ctx context.Context,
		cmd command.InitDirectUploadCommand,
	) (*response.InitDirectUploadResponse, error)
	// ConfirmDirectUpload 确认客户端直传结果，向存储核验真实对象并持久化文件记录。
	ConfirmDirectUpload(ctx context.Context, ticketID string) (*response.FileResponse, error)
}

type uploaderApplicationService struct {
	baseTraceSpanName      string
	uploaderService        service.UploaderDomainService
	eventPublisher         sharedPort.EventPublisher
	txManager              sharedPort.TransactionManager
	fileRepository         fileRepository.FileRepository
	uploaderRepository     fileRepository.UploaderRepository
	directUploadRepository fileRepository.DirectUploadRepository
	storage                filePort.FileStorage
	directStorage          filePort.DirectUploadStorage
	policy                 filePort.FilePolicy
}

// NewUploaderApplicationService 创建文件上传应用服务。
func NewUploaderApplicationService(
	uploaderService service.UploaderDomainService,
	eventPublisher sharedPort.EventPublisher,
	txManager sharedPort.TransactionManager,
	fileRepository fileRepository.FileRepository,
	uploaderRepository fileRepository.UploaderRepository,
	directUploadRepository fileRepository.DirectUploadRepository,
	storage filePort.FileStorage,
	directStorage filePort.DirectUploadStorage,
	policy filePort.FilePolicy,
) UploaderApplicationService {
	return &uploaderApplicationService{
		baseTraceSpanName:      "application.file.UploaderApplicationService",
		uploaderService:        uploaderService,
		eventPublisher:         eventPublisher,
		txManager:              txManager,
		fileRepository:         fileRepository,
		uploaderRepository:     uploaderRepository,
		directUploadRepository: directUploadRepository,
		storage:                storage,
		directStorage:          directStorage,
		policy:                 policy,
	}
}

func (svc *uploaderApplicationService) UploadFile(
	ctx context.Context,
	cmd command.UploadFileCommand,
) (*response.FileResponse, error) {
	spanCtx, span := trace.Tracer().Start(ctx, svc.baseTraceSpanName+".UploadFile")
	defer span.End()

	f, err := svc.uploaderService.UploadFile(spanCtx, fileModel.UploadInput{
		Filename:    cmd.Filename,
		Size:        cmd.Size,
		ContentType: cmd.ContentType,
		Body:        cmd.Body,
	})
	if err != nil {
		logger.Error(spanCtx, err.Error(), logger.ErrorField(err))
		return nil, err
	}

	if err = svc.txManager.Transaction(spanCtx, func(txCtx context.Context) error {
		return svc.fileRepository.Save(txCtx, f)
	}); err != nil {
		// 落库失败时使用独立超时上下文补偿删除对象，避免遗留孤儿文件。
		svc.compensateDelete(spanCtx, f.Path)
		logger.Error(spanCtx, "保存文件记录失败", logger.ErrorField(err))
		return nil, fileErrors.ErrFileRecordSaveFailed.Wrap(err)
	}

	svc.publishUploadedEvent(spanCtx, f)

	fileRes := &response.FileResponse{}
	fileRes.FromDomainModel(f, resolveAccessURL(spanCtx, svc.storage, f.Path))
	return fileRes, nil
}

func (svc *uploaderApplicationService) InitMultipartUpload(
	ctx context.Context,
	filename string,
	fileSize int64,
) (*response.InitMultipartUploadResponse, error) {
	spanCtx, span := trace.Tracer().Start(ctx, svc.baseTraceSpanName+".InitMultipartUpload")
	defer span.End()

	mu, err := svc.uploaderService.InitMultipartUpload(spanCtx, filename, fileSize)
	if err != nil {
		logger.Error(spanCtx, err.Error(), logger.ErrorField(err))
		return nil, err
	}

	if err = svc.uploaderRepository.CreateMultipartUpload(spanCtx, mu); err != nil {
		// 入库前断开的请求也需要回滚，此时定时任务还查不到这次上传。
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(spanCtx), 5*time.Second)
		defer cancel()
		err = errors.Join(err, svc.storage.AbortMultipartUpload(cleanup, mu.Path, mu.UploadID))
		logger.Error(
			spanCtx,
			"创建分片上传记录失败",
			logger.AddField("upload_id", mu.UploadID),
			logger.AddField("path", mu.Path),
			logger.ErrorField(err),
		)
		return nil, fileErrors.ErrMultipartInitFailed.Wrap(err)
	}

	return &response.InitMultipartUploadResponse{
		UploadId: mu.UploadID,
		Path:     mu.Path,
		URL:      resolveAccessURL(spanCtx, svc.storage, mu.Path),
	}, nil
}

func (svc *uploaderApplicationService) UploadPart(
	ctx context.Context,
	cmd command.UploadPartCommand,
) (*response.Part, error) {
	spanCtx, span := trace.Tracer().Start(ctx, svc.baseTraceSpanName+".UploadPart")
	defer span.End()

	// 阶段 1：无锁读取分片会话并验证有效性，避免在 DB 行锁事务内执行大文件 I/O。
	mu, err := svc.uploaderRepository.FindPendingMultipartUpload(spanCtx, cmd.UploadID)
	if err != nil {
		logger.Error(spanCtx, err.Error(), logger.ErrorField(err))
		return nil, err
	}
	if mu == nil || mu.Expired(time.Now()) {
		return nil, fileErrors.ErrMultipartStatusFailed
	}
	if !svc.pathMatches(cmd.Path, mu.Path) {
		return nil, fileErrors.ErrMultipartUploadFailed
	}

	// 阶段 2：锁外并发执行分片存储上传。
	part, err := svc.uploaderService.UploadPart(
		spanCtx,
		mu.Path,
		mu.UploadID,
		cmd.PartNumber,
		cmd.Body,
		cmd.Size,
	)
	if err != nil {
		logger.Error(spanCtx, err.Error(), logger.ErrorField(err))
		return nil, err
	}

	// 阶段 3：短事务加锁确认会话仍有效并续租，防止与并发取消/完成/清理产生竞态。
	if err = svc.withActiveUpload(spanCtx, cmd.UploadID, func(_ context.Context, locked *fileModel.MultipartUpload) error {
		locked.Renew(time.Now())
		return nil
	}); err != nil {
		logger.Error(spanCtx, err.Error(), logger.ErrorField(err))
		return nil, err
	}

	return &response.Part{
		PartNumber: part.PartNumber,
		ETag:       part.ETag,
		Size:       part.Size,
	}, nil
}

func (svc *uploaderApplicationService) pathMatches(provided, expected string) bool {
	if provided == "" || provided == expected {
		return true
	}
	if svc.storage == nil {
		return false
	}
	parsed, err := svc.storage.ParsePath(provided)
	return err == nil && parsed == expected
}

func (svc *uploaderApplicationService) CompleteMultipartUpload(
	ctx context.Context,
	uploadID string,
	parts []command.Part,
) (*response.FileResponse, error) {
	spanCtx, span := trace.Tracer().Start(ctx, svc.baseTraceSpanName+".CompleteMultipartUpload")
	defer span.End()

	var f *fileModel.File
	var completionErr error
	var saveErr bool
	err := svc.withActiveUpload(spanCtx, uploadID, func(tx context.Context, mu *fileModel.MultipartUpload) error {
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
			saveErr = true
			return fileErrors.ErrMultipartCompleteFailed.Wrap(err)
		}
		mu.Complete()
		return nil
	})
	if err = errors.Join(completionErr, err); err != nil {
		// 对象合并已发布但 DB 保存回滚时，补偿删除已发布对象。
		if saveErr && f != nil {
			svc.compensateDelete(spanCtx, f.Path)
		}
		logger.Error(spanCtx, "完成分片上传失败", logger.ErrorField(err))
		return nil, err
	}

	svc.publishUploadedEvent(spanCtx, f)

	fileRes := &response.FileResponse{}
	fileRes.FromDomainModel(f, resolveAccessURL(spanCtx, svc.storage, f.Path))
	return fileRes, nil
}

func (svc *uploaderApplicationService) AbortMultipartUpload(ctx context.Context, uploadID string) error {
	spanCtx, span := trace.Tracer().Start(ctx, svc.baseTraceSpanName+".AbortMultipartUpload")
	defer span.End()

	err := svc.withActiveUpload(spanCtx, uploadID, func(tx context.Context, mu *fileModel.MultipartUpload) error {
		if abortErr := svc.storage.AbortMultipartUpload(tx, mu.Path, mu.UploadID); abortErr != nil {
			return fileErrors.ErrMultipartAbortFailed.Wrap(abortErr)
		}
		mu.Abort()
		return nil
	})
	if err != nil {
		logger.Error(spanCtx, "取消分片上传失败", logger.ErrorField(err))
		return err
	}
	return nil
}

func (svc *uploaderApplicationService) MultipartUploadStatus(
	ctx context.Context,
	uploadID string,
) (*response.MultipartUploadStatusResponse, error) {
	spanCtx, span := trace.Tracer().Start(ctx, svc.baseTraceSpanName+".MultipartUploadStatus")
	defer span.End()

	var parts []fileModel.Part
	var relPath string
	err := svc.withActiveUpload(spanCtx, uploadID, func(tx context.Context, mu *fileModel.MultipartUpload) error {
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
		Path:  relPath,
		URL:   resolveAccessURL(spanCtx, svc.storage, relPath),
	}, nil
}

func (svc *uploaderApplicationService) InitDirectUpload(
	ctx context.Context,
	cmd command.InitDirectUploadCommand,
) (*response.InitDirectUploadResponse, error) {
	spanCtx, span := trace.Tracer().Start(ctx, svc.baseTraceSpanName+".InitDirectUpload")
	defer span.End()

	mode := cmd.Mode
	if mode == "" {
		mode = fileModel.DirectUploadModePut
	}
	if svc.directStorage == nil || !svc.directStorage.SupportsDirectUpload(mode) {
		return nil, fileErrors.ErrDirectUploadUnsupported
	}

	du, err := svc.uploaderService.PrepareDirectUpload(spanCtx, cmd.Filename, cmd.FileSize, mode)
	if err != nil {
		logger.Error(spanCtx, err.Error(), logger.ErrorField(err))
		return nil, err
	}

	ttl := time.Until(du.ExpiresAt)
	if ttl <= 0 {
		ttl = svc.policy.DirectUploadTicketTTL()
	}

	res := &response.InitDirectUploadResponse{
		TicketID:  du.TicketID,
		Path:      du.Path,
		Mode:      string(du.Mode),
		ExpiresAt: du.ExpiresAt,
	}

	switch du.Mode {
	case fileModel.DirectUploadModePut:
		signedURL, serr := svc.directStorage.SignPutURL(spanCtx, du.Path, du.MimeType, ttl)
		if serr != nil {
			return nil, fileErrors.ErrDirectUploadInitFailed.Wrap(serr)
		}
		res.URL = signedURL
		res.Method = http.MethodPut
		res.Headers = map[string]string{
			"Content-Type": du.MimeType,
		}
	case fileModel.DirectUploadModePost:
		_, maxSize := svc.policy.Allow(fileModel.DetermineMediaType(du.Ext, du.MimeType))
		if cmd.FileSize > 0 && (maxSize <= 0 || cmd.FileSize < maxSize) {
			maxSize = cmd.FileSize
		}
		policy, serr := svc.directStorage.SignPostPolicy(spanCtx, filePort.PostPolicyRequest{
			Path:        du.Path,
			ContentType: du.MimeType,
			MinSize:     1,
			MaxSize:     maxSize,
			Expires:     ttl,
		})
		if serr != nil {
			return nil, fileErrors.ErrDirectUploadInitFailed.Wrap(serr)
		}
		res.URL = policy.URL
		res.Method = policy.Method
		res.Fields = policy.Fields
		if !policy.ExpiresAt.IsZero() {
			res.ExpiresAt = policy.ExpiresAt
			du.ExpiresAt = policy.ExpiresAt
		}
	default:
		return nil, fileErrors.ErrDirectUploadInitFailed
	}

	if err = svc.directUploadRepository.CreateDirectUpload(spanCtx, du); err != nil {
		logger.Error(spanCtx, "保存直传会话失败", logger.ErrorField(err))
		return nil, fileErrors.ErrDirectUploadInitFailed.Wrap(err)
	}

	return res, nil
}

func (svc *uploaderApplicationService) ConfirmDirectUpload(
	ctx context.Context,
	ticketID string,
) (*response.FileResponse, error) {
	spanCtx, span := trace.Tracer().Start(ctx, svc.baseTraceSpanName+".ConfirmDirectUpload")
	defer span.End()

	if ticketID == "" {
		return nil, fileErrors.ErrDirectUploadNotFound
	}

	var f *fileModel.File
	var confirmErr error
	var cleanupObjectPath string
	err := svc.txManager.Transaction(spanCtx, func(tx context.Context) error {
		du, lerr := svc.directUploadRepository.LockPendingDirectUpload(tx, ticketID, false)
		if lerr != nil {
			return lerr
		}
		if du == nil {
			return fileErrors.ErrDirectUploadNotFound
		}
		if du.Expired(time.Now()) {
			du.Cancel()
			// 超时未确认的直传对象可能已被客户端写入，需一并清理避免孤儿对象残留。
			cleanupObjectPath = du.Path
			confirmErr = fileErrors.ErrDirectUploadExpired
			return svc.directUploadRepository.SaveDirectUploadState(tx, du)
		}

		meta, serr := svc.storage.Stat(tx, du.Path)
		if serr != nil {
			// 对象尚未上传完成时保留待确认会话，允许客户端稍后重试确认。
			if errors.Is(serr, fileErrors.ErrFileNotFound) {
				return fileErrors.ErrFileNotFound
			}
			return fileErrors.ErrDirectUploadConfirmFailed.Wrap(serr)
		}

		header, herr := svc.sniffObjectHeader(tx, du.Path, meta.Size)
		if herr != nil {
			return fileErrors.ErrDirectUploadConfirmFailed.Wrap(herr)
		}

		validated, verr := svc.uploaderService.ValidateConfirmedDirectUpload(tx, du, meta, header)
		if verr != nil {
			du.Cancel()
			cleanupObjectPath = du.Path
			confirmErr = verr
			return svc.directUploadRepository.SaveDirectUploadState(tx, du)
		}

		if serr = svc.fileRepository.Save(tx, validated); serr != nil {
			return fileErrors.ErrFileRecordSaveFailed.Wrap(serr)
		}
		du.Confirm()
		if serr = svc.directUploadRepository.SaveDirectUploadState(tx, du); serr != nil {
			return fileErrors.ErrDirectUploadConfirmFailed.Wrap(serr)
		}
		f = validated
		return nil
	})
	if cleanupObjectPath != "" {
		svc.compensateDelete(spanCtx, cleanupObjectPath)
	}
	if err = errors.Join(confirmErr, err); err != nil {
		logger.Error(spanCtx, "确认客户端直传失败", logger.ErrorField(err))
		return nil, err
	}

	svc.publishUploadedEvent(spanCtx, f)

	fileRes := &response.FileResponse{}
	fileRes.FromDomainModel(f, resolveAccessURL(spanCtx, svc.storage, f.Path))
	return fileRes, nil
}

func (svc *uploaderApplicationService) sniffObjectHeader(
	ctx context.Context,
	filePath string,
	size int64,
) ([]byte, error) {
	if size <= 0 || svc.storage == nil {
		return nil, nil
	}
	const sniffLen int64 = 512
	readLen := min(size, sniffLen)
	rc, err := svc.storage.Open(ctx, filePath, &fileModel.ByteRange{
		Offset: 0,
		Length: readLen,
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	buf := make([]byte, readLen)
	n, err := io.ReadFull(rc, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	return buf[:n], nil
}

func (svc *uploaderApplicationService) compensateDelete(ctx context.Context, filePath string) {
	if svc.storage == nil || filePath == "" {
		return
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if delErr := svc.storage.Delete(cleanup, filePath); delErr != nil {
		logger.Warn(
			ctx,
			"补偿删除孤儿存储对象失败",
			logger.AddField("path", filePath),
			logger.ErrorField(delErr),
		)
	}
}

func (svc *uploaderApplicationService) publishUploadedEvent(ctx context.Context, f *fileModel.File) {
	if svc.eventPublisher == nil || f == nil {
		return
	}
	// 领域事件统一携带纯逻辑路径，避免因域名变更或私有桶签名过期导致消费端失效。
	evt := fileEvent.NewFileUploadedEvent(f.ID, f.Name.String(), f.Path, f.Size)
	if err := svc.eventPublisher.Publish(ctx, domainEvent.DomainEvent[any]{
		Type:          evt.Type,
		AggregateID:   evt.AggregateID,
		AggregateName: evt.AggregateName,
		Payload:       evt.Payload,
	}); err != nil {
		logger.Warn(
			ctx,
			"发布文件上传事件失败",
			logger.ErrorField(err),
		)
	}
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
		if err = fn(tx, mu); err != nil {
			return err
		}
		return svc.uploaderRepository.SaveMultipartUploadState(tx, mu)
	})
}

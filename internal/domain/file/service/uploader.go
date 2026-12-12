package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/goairix/app/internal/domain/file/errors"
	"github.com/goairix/app/internal/domain/file/model"
	filePort "github.com/goairix/app/internal/domain/file/port"
	"github.com/goairix/app/internal/domain/file/repository"
	"github.com/goairix/app/internal/domain/file/valueobject"
)

const sniffHeaderBytes = 512

// UploaderDomainService 文件上传领域服务（与传输协议无关）。
type UploaderDomainService interface {
	// UploadFile 普通文件上传，校验策略并写入存储，返回仅含逻辑路径的文件模型。
	UploadFile(ctx context.Context, input model.UploadInput) (*model.File, error)
	// InitMultipartUpload 校验策略并在存储侧初始化分片上传会话。
	InitMultipartUpload(ctx context.Context, filename string, fileSize int64) (*model.MultipartUpload, error)
	// UploadPart 上传单个分片并返回存储侧校验后的分片元数据。
	UploadPart(
		ctx context.Context,
		filePath string,
		uploadID string,
		partNumber int,
		body io.Reader,
		size int64,
	) (*model.Part, error)
	// CompleteMultipartUpload 校验已上传分片的真实大小与 ETag，合并发布对象并返回文件模型。
	CompleteMultipartUpload(ctx context.Context, mu *model.MultipartUpload, parts []model.Part) (*model.File, error)
	// MultipartUploadStatus 查询存储侧已上传分片列表与逻辑路径。
	MultipartUploadStatus(ctx context.Context, mu *model.MultipartUpload) ([]model.Part, string, error)
	// PrepareDirectUpload 校验直传参数并生成待确认直传会话模型。
	PrepareDirectUpload(
		ctx context.Context,
		filename string,
		fileSize int64,
		mode model.DirectUploadMode,
	) (*model.DirectUpload, error)
	// ValidateConfirmedDirectUpload 根据存储侧真实对象元信息与头部字节校验直传结果并构建文件模型。
	ValidateConfirmedDirectUpload(
		ctx context.Context,
		du *model.DirectUpload,
		meta *filePort.ObjectMeta,
		header []byte,
	) (*model.File, error)
}

type uploaderDomainService struct {
	fileRepository repository.FileRepository
	storage        filePort.FileStorage
	policy         filePort.FilePolicy
}

// NewUploaderDomainService 创建文件上传领域服务。
func NewUploaderDomainService(
	fileRepository repository.FileRepository,
	storage filePort.FileStorage,
	policy filePort.FilePolicy,
) UploaderDomainService {
	return &uploaderDomainService{
		fileRepository: fileRepository,
		storage:        storage,
		policy:         policy,
	}
}

// generateFilePath 生成不含域名与首尾斜杠的逻辑存储路径。
func (svc *uploaderDomainService) generateFilePath(ext string) (string, error) {
	cleaned := strings.ToLower(strings.TrimLeft(strings.TrimSpace(ext), "."))
	if cleaned == "" || strings.ContainsAny(cleaned, `/\`) || strings.Contains(cleaned, "..") {
		cleaned = "bin"
	}

	now := time.Now()
	dateDir := now.Format("2006/01/02")

	// 生成唯一文件名部分（纳秒时间戳+随机熵）
	randomBytes := make([]byte, 4)
	if _, err := rand.Read(randomBytes); err != nil {
		return "", err
	}

	fileName := fmt.Sprintf(
		"%d_%s.%s",
		now.UnixNano(),
		base64.RawURLEncoding.EncodeToString(randomBytes),
		cleaned,
	)

	return path.Join("resources", dateDir, fileName), nil
}

// checkFileAllow 校验扩展名是否在允许列表且文件大小未超过限制。
func (svc *uploaderDomainService) checkFileAllow(ext, mimeType string, size int64) error {
	if size < 0 {
		return errors.ErrFileUploadFailed
	}
	trimmedExt := strings.ToLower(strings.TrimLeft(ext, "."))
	mediaType := model.DetermineMediaType(trimmedExt, mimeType)

	allowedExts, maxSize := svc.policy.Allow(mediaType)
	if !slices.Contains(allowedExts, trimmedExt) {
		return errors.ErrFileInvalidType
	}
	if size > maxSize {
		return errors.ErrFileSizeExceeded
	}
	return nil
}

func (svc *uploaderDomainService) UploadFile(ctx context.Context, input model.UploadInput) (*model.File, error) {
	if input.Body == nil || input.Size < 0 {
		return nil, errors.ErrFileUploadFailed
	}

	ext := model.ExtractExtension(input.Filename)
	mimeType := svc.storage.InferContentType(input.Filename, input.ContentType)

	// 读取前 512 字节用于内容安全嗅探，随后拼回无损流上传。
	header := make([]byte, sniffHeaderBytes)
	n, readErr := io.ReadFull(input.Body, header)
	if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
		return nil, errors.ErrFileUploadFailed.Wrap(readErr)
	}
	header = header[:n]
	if n > 0 {
		sniffed := http.DetectContentType(header)
		if isDangerousContentMismatch(model.DetermineMediaType(ext, mimeType), sniffed) {
			return nil, errors.ErrFileInvalidType
		}
		if mimeType == "application/octet-stream" && sniffed != "" {
			mimeType = sniffed
		}
	}

	if err := svc.checkFileAllow(ext, mimeType, input.Size); err != nil {
		return nil, err
	}

	exists, err := svc.fileRepository.CheckFileNameExists(ctx, input.Filename, uuid.Nil)
	if err != nil {
		return nil, errors.ErrFileCheckFailed.Wrap(err)
	}
	if exists {
		return nil, errors.ErrFileNameExists
	}

	// 生成逻辑路径并在上传前校验领域模型，避免非法文件上传后遗留孤儿对象。
	filePath, err := svc.generateFilePath(ext)
	if err != nil {
		return nil, errors.ErrFileUploadFailed.Wrap(err)
	}
	f := model.NewFile(
		input.Filename,
		ext,
		filePath,
		mimeType,
		uint64(input.Size),
	)
	if err = f.Validate(); err != nil {
		return nil, err
	}

	fullBody := io.MultiReader(bytes.NewReader(header), input.Body)
	if err = svc.storage.Upload(ctx, filePath, fullBody, input.Size, mimeType); err != nil {
		return nil, errors.ErrFileUploadFailed.Wrap(err)
	}

	return f, nil
}

// isDangerousContentMismatch 拦截将 HTML/脚本等危险内容伪装成图片或音视频上传的行为。
func isDangerousContentMismatch(mediaType valueobject.MediaType, sniffed string) bool {
	if mediaType != valueobject.MediaTypeImage &&
		mediaType != valueobject.MediaTypeAudio &&
		mediaType != valueobject.MediaTypeVideo {
		return false
	}
	lower := strings.ToLower(sniffed)
	return strings.HasPrefix(lower, "text/html") ||
		strings.HasPrefix(lower, "text/javascript") ||
		strings.HasPrefix(lower, "application/javascript") ||
		strings.HasPrefix(lower, "image/svg+xml")
}

func (svc *uploaderDomainService) InitMultipartUpload(
	ctx context.Context,
	filename string,
	fileSize int64,
) (*model.MultipartUpload, error) {
	if strings.TrimSpace(filename) == "" {
		return nil, errors.ErrFileNameEmpty
	}
	ext := model.ExtractExtension(filename)
	mimeType := svc.storage.InferContentType(filename, "")

	if err := svc.checkFileAllow(ext, mimeType, fileSize); err != nil {
		return nil, err
	}

	exists, err := svc.fileRepository.CheckFileNameExists(ctx, filename, uuid.Nil)
	if err != nil {
		return nil, errors.ErrFileCheckFailed.Wrap(err)
	}
	if exists {
		return nil, errors.ErrFileNameExists
	}

	filePath, err := svc.generateFilePath(ext)
	if err != nil {
		return nil, errors.ErrMultipartInitFailed.Wrap(err)
	}

	uploadID, err := svc.storage.InitMultipartUpload(ctx, filePath, mimeType)
	if err != nil {
		return nil, errors.ErrMultipartInitFailed.Wrap(err)
	}

	return model.NewMultipartUpload(
		filename,
		filePath,
		uint64(fileSize),
		mimeType,
		ext,
		uploadID,
	), nil
}

func (svc *uploaderDomainService) UploadPart(
	ctx context.Context,
	filePath string,
	uploadID string,
	partNumber int,
	body io.Reader,
	size int64,
) (*model.Part, error) {
	if body == nil || size < 0 || partNumber < 1 {
		return nil, errors.ErrMultipartUploadFailed
	}

	part, err := svc.storage.UploadPart(ctx, filePath, uploadID, partNumber, body, size)
	if err != nil {
		return nil, errors.ErrMultipartUploadFailed.Wrap(err)
	}
	return &part, nil
}

func (svc *uploaderDomainService) CompleteMultipartUpload(
	ctx context.Context,
	mu *model.MultipartUpload,
	parts []model.Part,
) (*model.File, error) {
	if len(parts) == 0 {
		return nil, errors.ErrMultipartCompleteFailed
	}

	// 以存储侧实际已上传分片作为权威来源，防止伪造分片大小或跳过上传。
	uploaded, err := svc.storage.ListUploadedParts(ctx, mu.Path, mu.UploadID)
	if err != nil {
		return nil, errors.ErrMultipartCompleteFailed.Wrap(err)
	}
	byNumber := make(map[int]model.Part, len(uploaded))
	for _, item := range uploaded {
		byNumber[item.PartNumber] = item
	}

	verified := make([]model.Part, 0, len(parts))
	seen := make(map[int]struct{}, len(parts))
	var totalSize int64
	for _, reqPart := range parts {
		if _, dup := seen[reqPart.PartNumber]; dup {
			return nil, errors.ErrMultipartCompleteFailed
		}
		seen[reqPart.PartNumber] = struct{}{}

		actual, ok := byNumber[reqPart.PartNumber]
		if !ok {
			return nil, errors.ErrMultipartCompleteFailed
		}
		if reqPart.ETag != "" &&
			strings.Trim(reqPart.ETag, "\"") != strings.Trim(actual.ETag, "\"") {
			return nil, errors.ErrMultipartCompleteFailed
		}
		totalSize += actual.Size
		verified = append(verified, actual)
	}

	if err = svc.checkFileAllow(mu.Ext, mu.MimeType, totalSize); err != nil {
		return nil, err
	}

	if err = svc.storage.CompleteMultipartUpload(ctx, mu.Path, mu.UploadID, verified); err != nil {
		return nil, errors.ErrMultipartCompleteFailed.Wrap(err)
	}

	f := model.NewFile(
		mu.FileName,
		mu.Ext,
		mu.Path,
		mu.MimeType,
		uint64(totalSize),
	)
	if err = f.Validate(); err != nil {
		return nil, err
	}

	return f, nil
}

func (svc *uploaderDomainService) MultipartUploadStatus(
	ctx context.Context,
	mu *model.MultipartUpload,
) ([]model.Part, string, error) {
	parts, err := svc.storage.ListUploadedParts(ctx, mu.Path, mu.UploadID)
	if err != nil {
		return nil, "", errors.ErrMultipartStatusFailed.Wrap(err)
	}

	return parts, mu.Path, nil
}

func (svc *uploaderDomainService) PrepareDirectUpload(
	ctx context.Context,
	filename string,
	fileSize int64,
	mode model.DirectUploadMode,
) (*model.DirectUpload, error) {
	if strings.TrimSpace(filename) == "" {
		return nil, errors.ErrFileNameEmpty
	}
	if mode == "" {
		mode = model.DirectUploadModePut
	}
	if mode != model.DirectUploadModePut && mode != model.DirectUploadModePost {
		return nil, errors.ErrDirectUploadInitFailed
	}

	ext := model.ExtractExtension(filename)
	mimeType := svc.storage.InferContentType(filename, "")
	if err := svc.checkFileAllow(ext, mimeType, fileSize); err != nil {
		return nil, err
	}

	exists, err := svc.fileRepository.CheckFileNameExists(ctx, filename, uuid.Nil)
	if err != nil {
		return nil, errors.ErrFileCheckFailed.Wrap(err)
	}
	if exists {
		return nil, errors.ErrFileNameExists
	}

	filePath, err := svc.generateFilePath(ext)
	if err != nil {
		return nil, errors.ErrDirectUploadInitFailed.Wrap(err)
	}

	ticketID := uuid.NewString()
	expiresAt := time.Now().Add(svc.policy.DirectUploadTicketTTL())
	return model.NewDirectUpload(
		ticketID,
		filename,
		filePath,
		uint64(fileSize),
		mimeType,
		ext,
		mode,
		expiresAt,
	), nil
}

func (svc *uploaderDomainService) ValidateConfirmedDirectUpload(
	_ context.Context,
	du *model.DirectUpload,
	meta *filePort.ObjectMeta,
	header []byte,
) (*model.File, error) {
	if du == nil || meta == nil {
		return nil, errors.ErrDirectUploadConfirmFailed
	}
	mimeType := du.MimeType
	if mimeType == "" || mimeType == "application/octet-stream" {
		if meta.ContentType != "" {
			mimeType = meta.ContentType
		}
	}
	if len(header) > 0 {
		sniffed := http.DetectContentType(header)
		if isDangerousContentMismatch(model.DetermineMediaType(du.Ext, mimeType), sniffed) {
			return nil, errors.ErrFileInvalidType
		}
		if mimeType == "" || mimeType == "application/octet-stream" {
			mimeType = sniffed
		}
	}
	if err := svc.checkFileAllow(du.Ext, mimeType, meta.Size); err != nil {
		return nil, err
	}
	f := model.NewFile(
		du.FileName,
		du.Ext,
		du.Path,
		mimeType,
		uint64(meta.Size),
	)
	if err := f.Validate(); err != nil {
		return nil, err
	}
	return f, nil
}

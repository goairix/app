package file

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/goairix/fs/v2"

	fileErrors "github.com/goairix/app/internal/domain/file/errors"
	domainModel "github.com/goairix/app/internal/domain/file/model"
	domainPort "github.com/goairix/app/internal/domain/file/port"
	infraStorage "github.com/goairix/app/internal/infrastructure/pkg/storage"
)

// StorageAdapter 将基础设施层 storage.Storage 适配为文件领域的 FileStorage 与 DirectUploadStorage 端口。
// 本适配器不直接依赖任何云厂商底层 SDK，全部能力均通过 fs/v2 标准接口与能力探测获取。
type StorageAdapter struct {
	st *infraStorage.Storage
}

var (
	_ domainPort.FileStorage         = (*StorageAdapter)(nil)
	_ domainPort.DirectUploadStorage = (*StorageAdapter)(nil)
)

// NewFileStorageAdapter 创建文件存储端口适配器。
func NewFileStorageAdapter(st *infraStorage.Storage) *StorageAdapter {
	return &StorageAdapter{st: st}
}

func (adapter *StorageAdapter) requireFS() (fs.FS, error) {
	if adapter == nil || adapter.st == nil || adapter.st.FS() == nil {
		return nil, fs.ErrUnsupported
	}
	return adapter.st.FS(), nil
}

// InferContentType 按显式值或文件扩展名推断 MIME 类型。
func (adapter *StorageAdapter) InferContentType(filePath, explicit string) string {
	return fs.InferContentType(filePath, explicit)
}

// Upload 使用 fs.Upload 流式上传对象（小文件直传，大文件自动并发分片并在失败时清理）。
func (adapter *StorageAdapter) Upload(
	ctx context.Context,
	path string,
	r io.Reader,
	size int64,
	contentType string,
) error {
	fsys, err := adapter.requireFS()
	if err != nil {
		return err
	}
	opts := []fs.UploadOption{
		fs.WithContentType(contentType),
	}
	if size >= 0 {
		opts = append(opts, fs.WithContentLength(size))
	}
	return fs.Upload(ctx, fsys, path, r, opts...)
}

// Open 按可选字节范围打开对象读取流。
func (adapter *StorageAdapter) Open(
	ctx context.Context,
	path string,
	byteRange *domainModel.ByteRange,
) (io.ReadCloser, error) {
	fsys, err := adapter.requireFS()
	if err != nil {
		return nil, fileErrors.ErrFileDownloadFailed.Wrap(err)
	}
	var opts []fs.GetOption
	if byteRange != nil {
		opts = append(opts, fs.WithRange(byteRange.Offset, byteRange.Length))
	}
	rc, err := fsys.Get(ctx, path, opts...)
	if err != nil {
		if errors.Is(err, fs.ErrNotFound) {
			return nil, fileErrors.ErrFileNotFound.Wrap(err)
		}
		if errors.Is(err, fs.ErrInvalidRange) {
			return nil, fileErrors.ErrFileInvalidRange.Wrap(err)
		}
		return nil, fileErrors.ErrFileDownloadFailed.Wrap(err)
	}
	return rc, nil
}

// Stat 查询存储对象的真实元信息。
func (adapter *StorageAdapter) Stat(ctx context.Context, path string) (*domainPort.ObjectMeta, error) {
	fsys, err := adapter.requireFS()
	if err != nil {
		return nil, err
	}
	info, err := fsys.Stat(ctx, path)
	if err != nil {
		if errors.Is(err, fs.ErrNotFound) {
			return nil, fileErrors.ErrFileNotFound.Wrap(err)
		}
		return nil, err
	}
	return &domainPort.ObjectMeta{
		Path:        info.Path,
		Size:        info.Size,
		ContentType: info.ContentType,
		ETag:        info.ETag,
		ModTime:     info.ModTime,
	}, nil
}

// Delete 幂等删除单个存储对象。
func (adapter *StorageAdapter) Delete(ctx context.Context, path string) error {
	fsys, err := adapter.requireFS()
	if err != nil {
		return err
	}
	return fsys.Delete(ctx, path)
}

// DeleteBatch 优先使用 fs.BatchDeleter 批量删除对象，不支持时降级为逐个幂等删除。
func (adapter *StorageAdapter) DeleteBatch(ctx context.Context, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	fsys, err := adapter.requireFS()
	if err != nil {
		return err
	}
	if batch, ok := adapter.st.BatchDeleter(); ok {
		return batch.DeleteBatch(ctx, paths)
	}
	var errs []error
	for _, p := range paths {
		if derr := fsys.Delete(ctx, p); derr != nil {
			errs = append(errs, derr)
		}
	}
	return errors.Join(errs...)
}

func (adapter *StorageAdapter) multipart() (fs.MultipartUploader, error) {
	if adapter == nil || adapter.st == nil {
		return nil, fs.ErrUnsupported
	}
	mp, ok := adapter.st.MultipartUploader()
	if !ok {
		return nil, fs.ErrUnsupported
	}
	return mp, nil
}

// InitMultipartUpload 初始化分片上传会话。
func (adapter *StorageAdapter) InitMultipartUpload(
	ctx context.Context,
	path string,
	contentType string,
) (string, error) {
	mp, err := adapter.multipart()
	if err != nil {
		return "", err
	}
	return mp.InitMultipart(ctx, path, fs.WithContentType(contentType))
}

// AbortMultipartUpload 幂等取消分片上传会话；若会话已不存在则视为成功。
func (adapter *StorageAdapter) AbortMultipartUpload(ctx context.Context, path, uploadID string) error {
	mp, err := adapter.multipart()
	if err != nil {
		return err
	}
	err = mp.AbortMultipart(ctx, path, uploadID)
	if infraStorage.IsMultipartNotFound(err) {
		return nil
	}
	return err
}

// UploadPart 上传单个分片并返回存储侧生成的分片元数据。
func (adapter *StorageAdapter) UploadPart(
	ctx context.Context,
	path string,
	uploadID string,
	partNumber int,
	r io.Reader,
	size int64,
) (domainModel.Part, error) {
	mp, err := adapter.multipart()
	if err != nil {
		return domainModel.Part{}, err
	}
	part, err := mp.UploadPart(ctx, path, uploadID, partNumber, r, size)
	if err != nil {
		return domainModel.Part{}, err
	}
	return domainModel.Part{
		PartNumber: part.PartNumber,
		ETag:       part.ETag,
		Size:       part.Size,
	}, nil
}

// CompleteMultipartUpload 合并分片并发布对象。
func (adapter *StorageAdapter) CompleteMultipartUpload(
	ctx context.Context,
	path string,
	uploadID string,
	parts []domainModel.Part,
) error {
	mp, err := adapter.multipart()
	if err != nil {
		return err
	}
	fsParts := make([]fs.MultipartPart, 0, len(parts))
	for _, p := range parts {
		fsParts = append(fsParts, fs.MultipartPart{
			PartNumber: p.PartNumber,
			ETag:       p.ETag,
			Size:       p.Size,
		})
	}
	return mp.CompleteMultipart(ctx, path, uploadID, fsParts)
}

// ListUploadedParts 列举存储侧已上传分片。
func (adapter *StorageAdapter) ListUploadedParts(
	ctx context.Context,
	path string,
	uploadID string,
) ([]domainModel.Part, error) {
	mp, err := adapter.multipart()
	if err != nil {
		return nil, err
	}
	fsParts, err := mp.ListParts(ctx, path, uploadID)
	if err != nil {
		return nil, err
	}
	parts := make([]domainModel.Part, len(fsParts))
	for i, p := range fsParts {
		parts[i] = domainModel.Part{
			PartNumber: p.PartNumber,
			ETag:       p.ETag,
			Size:       p.Size,
		}
	}
	return parts, nil
}

// AccessURL 生成对象的对外访问地址。
func (adapter *StorageAdapter) AccessURL(
	ctx context.Context,
	path string,
	expires time.Duration,
) (string, error) {
	if adapter == nil || adapter.st == nil {
		return "", fs.ErrUnsupported
	}
	var opts []fs.URLOption
	if expires > 0 {
		opts = append(opts, fs.WithExpires(expires))
	}
	return adapter.st.URL(ctx, path, opts...)
}

// ParsePath 从完整访问 URL 或相对路径提取规范化逻辑路径。
func (adapter *StorageAdapter) ParsePath(rawURL string) (string, error) {
	if adapter == nil || adapter.st == nil {
		return "", fs.ErrUnsupported
	}
	return adapter.st.ParsePath(rawURL)
}

// SupportsDirectUpload 报告当前驱动是否支持指定模式的客户端直传。
func (adapter *StorageAdapter) SupportsDirectUpload(mode domainModel.DirectUploadMode) bool {
	if adapter == nil || adapter.st == nil {
		return false
	}
	caps := adapter.st.Capabilities()
	switch mode {
	case domainModel.DirectUploadModePut:
		return caps.URLSigner
	case domainModel.DirectUploadModePost:
		return caps.PostPolicy
	default:
		return false
	}
}

// SignPutURL 生成客户端预签名 PUT 直传地址。
func (adapter *StorageAdapter) SignPutURL(
	ctx context.Context,
	path string,
	contentType string,
	expires time.Duration,
) (string, error) {
	if adapter == nil || adapter.st == nil {
		return "", fileErrors.ErrDirectUploadUnsupported.Wrap(fs.ErrUnsupported)
	}
	var opts []fs.URLOption
	if contentType != "" {
		opts = append(opts, fs.WithContentType(contentType))
	}
	if expires > 0 {
		opts = append(opts, fs.WithExpires(expires))
	}
	u, err := adapter.st.SignPutURL(ctx, path, opts...)
	if err != nil {
		if errors.Is(err, fs.ErrUnsupported) {
			return "", fileErrors.ErrDirectUploadUnsupported.Wrap(err)
		}
		return "", err
	}
	return u, nil
}

// SignPostPolicy 生成客户端 multipart/form-data 表单直传策略。
func (adapter *StorageAdapter) SignPostPolicy(
	ctx context.Context,
	req domainPort.PostPolicyRequest,
) (*domainPort.PostPolicy, error) {
	if adapter == nil || adapter.st == nil {
		return nil, fileErrors.ErrDirectUploadUnsupported.Wrap(fs.ErrUnsupported)
	}
	var opts []fs.PostPolicyOption
	if req.Expires > 0 {
		opts = append(opts, fs.WithExpires(req.Expires))
	}
	if req.ContentType != "" {
		opts = append(opts, fs.WithContentType(req.ContentType))
	}
	if req.MaxSize > 0 {
		opts = append(opts, fs.WithContentLengthRange(req.MinSize, req.MaxSize))
	}
	policy, err := adapter.st.SignPostPolicy(ctx, req.Path, opts...)
	if err != nil {
		if errors.Is(err, fs.ErrUnsupported) {
			return nil, fileErrors.ErrDirectUploadUnsupported.Wrap(err)
		}
		return nil, err
	}
	return &domainPort.PostPolicy{
		URL:       policy.URL,
		Method:    policy.Method,
		Fields:    policy.Fields,
		ExpiresAt: policy.ExpiresAt,
	}, nil
}

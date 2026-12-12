package port

import (
	"context"
	"io"
	"time"

	"github.com/goairix/app/internal/domain/file/model"
)

// ObjectMeta 描述底层存储中已存在对象的真实元信息。
type ObjectMeta struct {
	Path        string
	Size        int64
	ContentType string
	ETag        string
	ModTime     time.Time
}

// PostPolicyRequest 描述生成客户端 POST 表单直传策略的约束参数。
type PostPolicyRequest struct {
	Path        string
	ContentType string
	MinSize     int64
	MaxSize     int64
	Expires     time.Duration
}

// PostPolicy 描述客户端执行 multipart/form-data 表单直传所需的地址与签名字段。
type PostPolicy struct {
	URL       string
	Method    string
	Fields    map[string]string
	ExpiresAt time.Time
}

// FileStorage 文件存储核心出站端口。
type FileStorage interface {
	// InferContentType 按显式值或文件扩展名推断 MIME 类型，无法推断时回退为 application/octet-stream。
	InferContentType(filePath, explicit string) string

	// Upload 流式上传对象。size < 0 表示长度未知，由底层自动缓冲首片或并发分片上传。
	Upload(ctx context.Context, path string, r io.Reader, size int64, contentType string) error
	// Open 按可选字节范围读取对象内容，调用方负责关闭返回流。
	Open(ctx context.Context, path string, byteRange *model.ByteRange) (io.ReadCloser, error)
	// Stat 查询对象的真实元信息；对象不存在时返回 domain/file/errors.ErrFileNotFound。
	Stat(ctx context.Context, path string) (*ObjectMeta, error)
	// Delete 幂等删除单个对象（对象不存在时返回 nil）。
	Delete(ctx context.Context, path string) error
	// DeleteBatch 幂等批量删除对象。
	DeleteBatch(ctx context.Context, paths []string) error

	// InitMultipartUpload 初始化分片上传会话，返回存储侧 uploadID。
	InitMultipartUpload(ctx context.Context, path string, contentType string) (string, error)
	// AbortMultipartUpload 幂等取消分片上传会话。
	AbortMultipartUpload(ctx context.Context, path, uploadID string) error
	// UploadPart 上传单个分片并返回存储侧生成的分片信息（含 ETag 与真实字节数）。
	UploadPart(
		ctx context.Context,
		path string,
		uploadID string,
		partNumber int,
		r io.Reader,
		size int64,
	) (model.Part, error)
	// CompleteMultipartUpload 合并已上传分片发布最终对象。
	CompleteMultipartUpload(ctx context.Context, path, uploadID string, parts []model.Part) error
	// ListUploadedParts 列举存储侧已成功上传的分片列表。
	ListUploadedParts(ctx context.Context, path, uploadID string) ([]model.Part, error)

	// AccessURL 生成对外访问地址（私有桶自动生成预签名下载链接）；expires <= 0 时使用默认有效期。
	// 当底层驱动不支持 URL 解析（如未配置 BaseURL 的本地存储）时返回错误。
	AccessURL(ctx context.Context, path string, expires time.Duration) (string, error)
	// ParsePath 从完整访问 URL 或相对路径提取规范化逻辑路径。
	ParsePath(rawURL string) (string, error)
}

// DirectUploadStorage 客户端直传能力端口（仅对象存储后端实现）。
type DirectUploadStorage interface {
	// SupportsDirectUpload 报告当前存储后端是否支持指定模式的客户端直传。
	SupportsDirectUpload(mode model.DirectUploadMode) bool
	// SignPutURL 生成客户端直传预签名 PUT URL。
	SignPutURL(ctx context.Context, path, contentType string, expires time.Duration) (string, error)
	// SignPostPolicy 生成客户端 multipart/form-data 表单直传策略签名。
	SignPostPolicy(ctx context.Context, req PostPolicyRequest) (*PostPolicy, error)
}

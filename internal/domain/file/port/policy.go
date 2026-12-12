package port

import (
	"time"

	"github.com/goairix/app/internal/domain/file/valueobject"
)

// FilePolicy 文件上传策略端口。
type FilePolicy interface {
	// Allow 返回指定媒体类型的允许扩展名（不含前导点号）与容量限制（字节）。
	Allow(mediaType valueobject.MediaType) (allowedExts []string, maxSize int64)
	// MaxUploadSize 返回所有媒体类型中允许的最大单文件大小（字节）。
	MaxUploadSize() int64
	// DirectUploadTicketTTL 返回客户端直传凭证及待确认会话的有效期。
	DirectUploadTicketTTL() time.Duration
}

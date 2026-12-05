package repository

import (
	"context"
	"time"

	"github.com/goairix/app/internal/domain/file/model"
)

// UploaderRepository 文件上传仓储接口
type UploaderRepository interface {
	// CreateMultipartUpload 创建分片上传记录
	CreateMultipartUpload(ctx context.Context, mu *model.MultipartUpload) error
	// LockPendingMultipartUpload locks one pending upload until the calling transaction ends.
	// A missing or terminal upload returns nil. Sweeps skip rows held by active requests.
	LockPendingMultipartUpload(ctx context.Context, id string, skipBusy bool) (*model.MultipartUpload, error)
	// CleanupCandidates returns a bounded page of expired or legacy session IDs after the cursor.
	CleanupCandidates(ctx context.Context, now time.Time, after string, limit int) ([]string, error)
	// SaveMultipartUploadState persists a locked session's lease and status.
	SaveMultipartUploadState(ctx context.Context, mu *model.MultipartUpload) error
	// DeleteMultipartUpload retires the locked record after storage confirms cleanup.
	DeleteMultipartUpload(ctx context.Context, id string) error
}

package repository

import (
	"context"
	"time"

	"github.com/goairix/app/internal/domain/file/model"
)

// UploaderRepository 文件分片上传仓储接口。
type UploaderRepository interface {
	// CreateMultipartUpload 创建分片上传记录。
	CreateMultipartUpload(ctx context.Context, mu *model.MultipartUpload) error
	// FindPendingMultipartUpload 无锁读取一条进行中的分片会话，不存在或已终态时返回 nil。
	FindPendingMultipartUpload(ctx context.Context, id string) (*model.MultipartUpload, error)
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

// DirectUploadRepository 客户端直传会话仓储接口。
type DirectUploadRepository interface {
	// CreateDirectUpload 创建一条待确认的客户端直传会话记录。
	CreateDirectUpload(ctx context.Context, du *model.DirectUpload) error
	// LockPendingDirectUpload 在事务内锁定一条待确认直传会话；不存在或已终态时返回 nil。
	// skipBusy 为 true 时在支持的数据库上跳过被其他事务锁定的行（供后台清理使用）。
	LockPendingDirectUpload(ctx context.Context, ticketID string, skipBusy bool) (*model.DirectUpload, error)
	// CleanupDirectUploadCandidates 按游标分页返回已过期的待确认直传凭证 ID。
	CleanupDirectUploadCandidates(ctx context.Context, now time.Time, after string, limit int) ([]string, error)
	// SaveDirectUploadState 持久化直传会话状态变更。
	SaveDirectUploadState(ctx context.Context, du *model.DirectUpload) error
	// DeleteDirectUpload 删除已确认完成清理的过期直传会话记录。
	DeleteDirectUpload(ctx context.Context, ticketID string) error
}

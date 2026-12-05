package file

import (
	"context"
	"time"

	"github.com/pkg/errors"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/goairix/app/internal/domain/file/model"
	"github.com/goairix/app/internal/domain/file/repository"
	"github.com/goairix/app/internal/infrastructure/persistence/entity/file"
	"github.com/goairix/app/internal/infrastructure/persistence/transactions"
)

type uploaderRepository struct {
	baseTraceSpanName string
	txManager         transactions.TransactionManager
}

func NewUploaderRepository(txManager transactions.TransactionManager) repository.UploaderRepository {
	return &uploaderRepository{
		baseTraceSpanName: "infrastructure.persistence.repository.file.UploaderRepository",
		txManager:         txManager,
	}
}

func (repo *uploaderRepository) CreateMultipartUpload(ctx context.Context, mu *model.MultipartUpload) error {
	dataModel := file.MultipartUpload{
		UploadID:  mu.UploadID,
		FileName:  mu.FileName,
		Path:      mu.Path,
		Size:      mu.Size,
		MimeType:  mu.MimeType,
		Ext:       mu.Ext,
		Status:    mu.Status,
		ExpiresAt: mu.ExpiresAt,
	}

	tx := repo.txManager.GetTx(ctx)
	if err := tx.Debug().Create(&dataModel).Error; err != nil {
		return err
	}
	mu.ID = dataModel.ID

	return nil
}

func (repo *uploaderRepository) LockPendingMultipartUpload(
	ctx context.Context,
	id string,
	skipBusy bool,
) (*model.MultipartUpload, error) {
	var mu file.MultipartUpload
	lock := clause.Locking{Strength: "UPDATE"}
	db := repo.txManager.GetTx(ctx)
	// MySQL 5.7 supports the blocking row lock; its wait is bounded by the sweep context.
	if skipBusy && db.Name() == "postgres" {
		lock.Options = "SKIP LOCKED"
	}
	err := db.Clauses(lock).
		Where("upload_id = ? AND status = ?", id, model.MultipartPending).Take(&mu).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return repo.multipartUploadFormModel(&mu), nil
}

func (repo *uploaderRepository) CleanupCandidates(
	ctx context.Context,
	now time.Time,
	after string,
	limit int,
) ([]string, error) {
	var ids []string
	err := repo.txManager.GetTx(ctx).Model(&file.MultipartUpload{}).
		Where(
			"status = ? AND (expires_at IS NULL OR expires_at <= ?) AND upload_id > ?",
			model.MultipartPending,
			now,
			after,
		).
		Order("upload_id").Limit(limit).Pluck("upload_id", &ids).Error
	return ids, err
}

func (repo *uploaderRepository) SaveMultipartUploadState(ctx context.Context, mu *model.MultipartUpload) error {
	return repo.txManager.GetTx(ctx).Model(&file.MultipartUpload{}).Where("upload_id = ?", mu.UploadID).
		Updates(map[string]any{"status": mu.Status, "expires_at": mu.ExpiresAt}).Error
}

func (repo *uploaderRepository) DeleteMultipartUpload(ctx context.Context, id string) error {
	return repo.txManager.GetTx(ctx).Where("upload_id = ?", id).Delete(&file.MultipartUpload{}).Error
}

func (repo *uploaderRepository) multipartUploadFormModel(mu *file.MultipartUpload) *model.MultipartUpload {
	return &model.MultipartUpload{
		ID:        mu.ID,
		FileName:  mu.FileName,
		Path:      mu.Path,
		Size:      mu.Size,
		MimeType:  mu.MimeType,
		Ext:       mu.Ext,
		UploadID:  mu.UploadID,
		Status:    mu.Status,
		CreatedAt: mu.CreatedAt.Time,
		ExpiresAt: mu.ExpiresAt,
	}
}

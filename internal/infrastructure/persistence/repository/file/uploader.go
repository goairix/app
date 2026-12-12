package file

import (
	"context"
	"errors"
	"time"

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

// NewUploaderRepository 创建分片上传仓储。
func NewUploaderRepository(txManager transactions.TransactionManager) repository.UploaderRepository {
	return &uploaderRepository{
		baseTraceSpanName: "infrastructure.persistence.repository.file.UploaderRepository",
		txManager:         txManager,
	}
}

// NewDirectUploadRepository 创建客户端直传会话仓储。
func NewDirectUploadRepository(txManager transactions.TransactionManager) repository.DirectUploadRepository {
	return &uploaderRepository{
		baseTraceSpanName: "infrastructure.persistence.repository.file.DirectUploadRepository",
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
	if err := tx.Create(&dataModel).Error; err != nil {
		return err
	}
	mu.ID = dataModel.ID
	mu.CreatedAt = dataModel.CreatedAt.Time

	return nil
}

func (repo *uploaderRepository) FindPendingMultipartUpload(
	ctx context.Context,
	id string,
) (*model.MultipartUpload, error) {
	var mu file.MultipartUpload
	err := repo.txManager.GetTx(ctx).
		Where("upload_id = ? AND status = ?", id, model.MultipartPending).
		Take(&mu).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return repo.multipartUploadFromModel(&mu), nil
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
	return repo.multipartUploadFromModel(&mu), nil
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

func (repo *uploaderRepository) multipartUploadFromModel(mu *file.MultipartUpload) *model.MultipartUpload {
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

func (repo *uploaderRepository) CreateDirectUpload(ctx context.Context, du *model.DirectUpload) error {
	row := file.DirectUpload{
		TicketID:  du.TicketID,
		FileName:  du.FileName,
		Path:      du.Path,
		Size:      du.Size,
		MimeType:  du.MimeType,
		Ext:       du.Ext,
		Mode:      string(du.Mode),
		Status:    du.Status,
		ExpiresAt: du.ExpiresAt,
	}
	tx := repo.txManager.GetTx(ctx)
	if err := tx.Create(&row).Error; err != nil {
		return err
	}
	du.ID = row.ID
	du.CreatedAt = row.CreatedAt.Time
	return nil
}

func (repo *uploaderRepository) LockPendingDirectUpload(
	ctx context.Context,
	ticketID string,
	skipBusy bool,
) (*model.DirectUpload, error) {
	var row file.DirectUpload
	lock := clause.Locking{Strength: "UPDATE"}
	db := repo.txManager.GetTx(ctx)
	if skipBusy && db.Name() == "postgres" {
		lock.Options = "SKIP LOCKED"
	}
	err := db.Clauses(lock).
		Where("ticket_id = ? AND status = ?", ticketID, model.DirectUploadPending).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &model.DirectUpload{
		ID:        row.ID,
		TicketID:  row.TicketID,
		FileName:  row.FileName,
		Path:      row.Path,
		Size:      row.Size,
		MimeType:  row.MimeType,
		Ext:       row.Ext,
		Mode:      model.DirectUploadMode(row.Mode),
		Status:    row.Status,
		ExpiresAt: row.ExpiresAt,
		CreatedAt: row.CreatedAt.Time,
	}, nil
}

func (repo *uploaderRepository) CleanupDirectUploadCandidates(
	ctx context.Context,
	now time.Time,
	after string,
	limit int,
) ([]string, error) {
	var ids []string
	err := repo.txManager.GetTx(ctx).Model(&file.DirectUpload{}).
		Where("status = ? AND expires_at <= ? AND ticket_id > ?", model.DirectUploadPending, now, after).
		Order("ticket_id").
		Limit(limit).
		Pluck("ticket_id", &ids).Error
	return ids, err
}

func (repo *uploaderRepository) SaveDirectUploadState(ctx context.Context, du *model.DirectUpload) error {
	return repo.txManager.GetTx(ctx).
		Model(&file.DirectUpload{}).
		Where("ticket_id = ?", du.TicketID).
		Updates(map[string]any{"status": du.Status}).Error
}

func (repo *uploaderRepository) DeleteDirectUpload(ctx context.Context, ticketID string) error {
	return repo.txManager.GetTx(ctx).Where("ticket_id = ?", ticketID).Delete(&file.DirectUpload{}).Error
}

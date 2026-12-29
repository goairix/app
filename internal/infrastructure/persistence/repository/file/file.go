package file

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/goairix/app/internal/domain/file/model"
	fileDomainRepository "github.com/goairix/app/internal/domain/file/repository"
	"github.com/goairix/app/internal/domain/file/valueobject"
	"github.com/goairix/app/internal/infrastructure/persistence/entity/file"
	"github.com/goairix/app/internal/infrastructure/persistence/repository"
	"github.com/goairix/app/internal/infrastructure/persistence/transactions"
)

type fileRepository struct {
	baseTraceSpanName string
	txManager         transactions.TransactionManager
}

// NewFileRepository 创建文件仓储实现（仅持久化纯逻辑路径，不耦合存储 URL 解析）。
func NewFileRepository(txManager transactions.TransactionManager) fileDomainRepository.FileRepository {
	return &fileRepository{
		baseTraceSpanName: "infrastructure.persistence.repository.file.FileRepository",
		txManager:         txManager,
	}
}

func (repo *fileRepository) FindList(
	ctx context.Context,
	query fileDomainRepository.FileQuery,
) ([]model.File, int64, error) {
	tx := repo.txManager.GetTx(ctx)

	db := tx.Model(&file.File{})

	if query.MediaType > 0 {
		db = db.Where("media_type = ?", query.MediaType)
	}

	if query.Keyword != "" {
		db = repository.WhereLike(db, "name", query.Keyword)
	}

	if query.StartTime != nil {
		db = db.Where("created_at >= ?", query.StartTime)
	}

	if query.EndTime != nil {
		db = db.Where("created_at <= ?", query.EndTime)
	}

	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []model.File{}, 0, nil
	}

	// 白名单校验排序字段，返回编译期常量并使用结构化 clause.OrderByColumn，彻底消除注入与污点传播。
	orderCol := allowedFileOrderColumn(query.OrderBy)
	desc := true
	if orderCol != "" {
		desc = !strings.EqualFold(query.OrderType, "asc")
	} else {
		orderCol = "created_at"
	}
	db = db.Order(clause.OrderByColumn{
		Column: clause.Column{Name: orderCol},
		Desc:   desc,
	})

	// 分页（强制默认与最大页大小，避免无 LIMIT 全表加载）
	page := query.Page
	if page <= 0 {
		page = 1
	}
	pageSize := query.PageSize
	if pageSize <= 0 {
		pageSize = 20
	} else if pageSize > 200 {
		pageSize = 200
	}
	offset := (page - 1) * pageSize
	if int64(offset) >= total {
		return []model.File{}, total, nil
	}
	db = db.Offset(offset).Limit(pageSize)

	var files []file.File
	if err := db.Find(&files).Error; err != nil {
		return nil, 0, err
	}

	return repo.fileListFromModel(files), total, nil
}

func allowedFileOrderColumn(column string) string {
	switch strings.ToLower(strings.TrimSpace(column)) {
	case "created_at":
		return "created_at"
	case "size":
		return "size"
	case "name":
		return "name"
	case "media_type":
		return "media_type"
	default:
		return ""
	}
}

func (repo *fileRepository) FindByID(ctx context.Context, id uuid.UUID) (*model.File, error) {
	tx := repo.txManager.GetTx(ctx)

	var f file.File
	err := tx.Where("id = ?", id).First(&f).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	return repo.fileFromModel(f), nil
}

func (repo *fileRepository) FindListByIds(ctx context.Context, ids []uuid.UUID) ([]model.File, error) {
	if len(ids) == 0 {
		return []model.File{}, nil
	}
	tx := repo.txManager.GetTx(ctx)

	var files []file.File
	if err := tx.Where("id IN ?", ids).Find(&files).Error; err != nil {
		return nil, err
	}

	return repo.fileListFromModel(files), nil
}

func (repo *fileRepository) Save(ctx context.Context, f *model.File) error {
	if f == nil {
		return errors.New("file cannot be nil")
	}

	dataModel := file.File{
		MediaType: f.MediaType.ToInt(),
		Name:      f.Name.String(),
		NameIndex: f.NameIndex,
		Path:      f.Path,
		Size:      f.Size,
		Ext:       f.Ext,
		MimeType:  f.MimeType,
		Status:    f.Status,
	}

	tx := repo.txManager.GetTx(ctx)
	if f.ID == uuid.Nil {
		if err := tx.Create(&dataModel).Error; err != nil {
			return err
		}
		f.ID = dataModel.ID
		f.CreatedAt = dataModel.CreatedAt.Time
	} else {
		return tx.Model(&file.File{}).Where("id = ?", f.ID).Updates(&dataModel).Error
	}

	return nil
}

func (repo *fileRepository) Delete(ctx context.Context, id uuid.UUID) error {
	tx := repo.txManager.GetTx(ctx)
	return tx.WithContext(ctx).Where("id = ?", id).Delete(&file.File{}).Error
}

func (repo *fileRepository) BatchDelete(ctx context.Context, ids []uuid.UUID) error {
	if len(ids) == 0 {
		return nil
	}
	tx := repo.txManager.GetTx(ctx)
	return tx.Where("id IN ?", ids).Delete(&file.File{}).Error
}

func (repo *fileRepository) CheckFileNameExists(_ context.Context, _ string, _ uuid.UUID) (bool, error) {
	return false, nil
}

func (repo *fileRepository) fileFromModel(m file.File) *model.File {
	return &model.File{
		ID:        m.ID,
		MediaType: valueobject.MediaType(m.MediaType),
		Name:      valueobject.FileName(m.Name),
		NameIndex: m.NameIndex,
		Path:      m.Path,
		Size:      m.Size,
		Ext:       m.Ext,
		MimeType:  m.MimeType,
		Status:    m.Status,
		CreatedAt: m.CreatedAt.Time,
	}
}

func (repo *fileRepository) fileListFromModel(files []file.File) []model.File {
	result := make([]model.File, len(files))
	for i, m := range files {
		result[i] = *repo.fileFromModel(m)
	}
	return result
}

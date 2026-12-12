package service

import (
	"context"

	"github.com/google/uuid"

	"github.com/goairix/app/internal/domain/file/errors"
	"github.com/goairix/app/internal/domain/file/model"
	"github.com/goairix/app/internal/domain/file/repository"
	"github.com/goairix/app/internal/domain/file/valueobject"
)

// FileDomainService 文件管理领域服务。
type FileDomainService interface {
	// CheckFileNameAvailable 检查文件名是否可用(查重名)。
	CheckFileNameAvailable(ctx context.Context, name string, excludeId uuid.UUID) error
	// Info 根据文件 ID 查询文件领域模型；不存在时返回 errors.ErrFileNotFound。
	Info(ctx context.Context, id uuid.UUID) (*model.File, error)
	// List 分页查询文件列表。
	List(
		ctx context.Context,
		mediaType valueobject.MediaType,
		keyword string,
		orderBy string,
		orderType string,
		page int,
		pageSize int,
	) ([]model.File, int64, error)
	// Delete 删除指定文件记录，并返回需同步清理的存储逻辑路径列表。
	Delete(ctx context.Context, id uuid.UUID, ids []uuid.UUID) ([]string, error)
}

type fileDomainService struct {
	fileRepository repository.FileRepository
}

// NewFileDomainService 创建文件管理领域服务。
func NewFileDomainService(fileRepository repository.FileRepository) FileDomainService {
	return &fileDomainService{
		fileRepository: fileRepository,
	}
}

func (svc *fileDomainService) CheckFileNameAvailable(ctx context.Context, name string, excludeId uuid.UUID) error {
	if name == "" {
		return errors.ErrFileNameEmpty
	}

	exists, err := svc.fileRepository.CheckFileNameExists(ctx, name, excludeId)
	if err != nil {
		return errors.ErrFileQueryFailed.Wrap(err)
	}
	if exists {
		return errors.ErrFileNameExists
	}

	return nil
}

func (svc *fileDomainService) Info(ctx context.Context, id uuid.UUID) (*model.File, error) {
	if id == uuid.Nil {
		return nil, errors.ErrFileIDEmpty
	}
	file, err := svc.fileRepository.FindByID(ctx, id)
	if err != nil {
		return nil, errors.ErrFileQueryFailed.Wrap(err)
	}
	if file == nil || file.ID == uuid.Nil {
		return nil, errors.ErrFileNotFound
	}
	return file, nil
}

const (
	defaultFileListPage     = 1
	defaultFileListPageSize = 20
	maxFileListPageSize     = 200
)

func (svc *fileDomainService) List(
	ctx context.Context,
	mediaType valueobject.MediaType,
	keyword string,
	orderBy string,
	orderType string,
	page int,
	pageSize int,
) ([]model.File, int64, error) {
	if page <= 0 {
		page = defaultFileListPage
	}
	if pageSize <= 0 {
		pageSize = defaultFileListPageSize
	} else if pageSize > maxFileListPageSize {
		pageSize = maxFileListPageSize
	}

	query := repository.FileQuery{
		MediaType: mediaType,
		Keyword:   keyword,
		OrderBy:   orderBy,
		OrderType: orderType,
		Page:      page,
		PageSize:  pageSize,
	}
	list, total, err := svc.fileRepository.FindList(ctx, query)
	if err != nil {
		return nil, 0, errors.ErrFileQueryFailed.Wrap(err)
	}
	return list, total, nil
}

func (svc *fileDomainService) Delete(ctx context.Context, id uuid.UUID, ids []uuid.UUID) ([]string, error) {
	paths := make([]string, 0, len(ids)+1)
	seen := make(map[string]struct{}, len(ids)+1)
	addPath := func(p string) {
		if p == "" {
			return
		}
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			paths = append(paths, p)
		}
	}

	if id != uuid.Nil {
		file, err := svc.fileRepository.FindByID(ctx, id)
		if err != nil {
			return nil, errors.ErrFileQueryFailed.Wrap(err)
		}
		if file == nil || file.ID == uuid.Nil {
			return nil, errors.ErrFileNotFound
		}
		if err = svc.fileRepository.Delete(ctx, id); err != nil {
			return nil, errors.ErrFileDeleteFailed.Wrap(err)
		}
		addPath(file.Path)
	}

	if len(ids) > 0 {
		files, err := svc.fileRepository.FindListByIds(ctx, ids)
		if err != nil {
			return nil, errors.ErrFileQueryFailed.Wrap(err)
		}
		if err = svc.fileRepository.BatchDelete(ctx, ids); err != nil {
			return nil, errors.ErrFileDeleteFailed.Wrap(err)
		}
		for _, f := range files {
			addPath(f.Path)
		}
	}

	return paths, nil
}

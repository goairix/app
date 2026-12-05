package cache

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	sharedVO "github.com/goairix/app/internal/domain/shared/valueobject"
	"github.com/goairix/app/internal/domain/user/model"
	userDomainRepo "github.com/goairix/app/internal/domain/user/repository"
	"github.com/goairix/app/internal/domain/user/valueobject"
	userAdapter "github.com/goairix/app/internal/infrastructure/adapter/user"
	persistCache "github.com/goairix/app/internal/infrastructure/persistence/cache"
	"github.com/goairix/app/internal/infrastructure/persistence/cache/contracts"
	userRepository "github.com/goairix/app/internal/infrastructure/persistence/repository/user"
	"github.com/goairix/app/internal/infrastructure/persistence/transactions"
	"github.com/goairix/app/internal/infrastructure/pkg/logger"
)

// 缓存DTO，避免领域值对象的私有字段导致JSON不完整
type userCacheDTO struct {
	ID                  uuid.UUID `json:"id"`
	Telephone           string    `json:"telephone"`
	WxUnionID           string    `json:"wx_union_id"`
	WxMiniProgramOpenID string    `json:"wx_mini_program_openid"`
	WxOfficialOpenID    string    `json:"wx_official_openid"`
	Nickname            string    `json:"nickname"`
	Avatar              string    `json:"avatar"`
	Status              uint8     `json:"status"`
	CreatedAt           time.Time `json:"created_at"`
}

// cachedUserRepository 仅缓存按 ID 展示的用户资料。认证状态和微信、手机号绑定由数据库直接返回。
type cachedUserRepository struct {
	userDomainRepo.UserRepository
	cache       *persistCache.TypedCache[userCacheDTO]
	cacheTTL    time.Duration
	avatarPaths *userAdapter.AvatarPaths
}

// NewCachedUserRepository 仅在有缓存后端时缓存用户资料，认证查询始终使用 SQL。
func NewCachedUserRepository(
	txManager transactions.TransactionManager,
	avatarPaths *userAdapter.AvatarPaths,
	backend contracts.Cache,
) userDomainRepo.UserRepository {
	repo := userRepository.NewUserRepository(txManager, avatarPaths)
	if backend == nil {
		return repo
	}
	cacheTTL := 10 * time.Minute
	tc := persistCache.NewTypedCache[userCacheDTO]("user", backend).WithDefaultTTL(cacheTTL)
	return &cachedUserRepository{
		UserRepository: repo,
		avatarPaths:    avatarPaths,
		cache:          tc,
		cacheTTL:       cacheTTL,
	}
}

func (r *cachedUserRepository) toDTO(ctx context.Context, u *model.User) *userCacheDTO {
	return &userCacheDTO{
		ID:                  u.ID,
		Telephone:           u.Telephone.Value(),
		WxUnionID:           u.WxUnionID.Value(),
		WxMiniProgramOpenID: u.WxMiniProgramOpenID.Value(),
		WxOfficialOpenID:    u.WxOfficialOpenID.Value(),
		Nickname:            u.Nickname,
		Avatar:              r.avatarPaths.PublicURL(ctx, u.Avatar),
		Status:              u.Status.Uint(),
		CreatedAt:           u.CreatedAt,
	}
}

func toDomain(dto *userCacheDTO) *model.User {
	tel, _ := sharedVO.NewTelephone(dto.Telephone)
	union, _ := valueobject.NewWxUnionID(dto.WxUnionID)
	wxmp, _ := valueobject.NewWxMiniProgramOpenID(dto.WxMiniProgramOpenID)
	wxoff, _ := valueobject.NewWxOfficialOpenID(dto.WxOfficialOpenID)
	avatar, _ := valueobject.NewAvatar(dto.Avatar)
	return &model.User{
		ID:                  dto.ID,
		Telephone:           tel,
		WxUnionID:           union,
		WxMiniProgramOpenID: wxmp,
		WxOfficialOpenID:    wxoff,
		Nickname:            dto.Nickname,
		Avatar:              avatar,
		Status:              sharedVO.BinaryStatusByUint(dto.Status),
		CreatedAt:           dto.CreatedAt,
	}
}

// errUserCacheMiss 用于向 GetOrLoad 表示记录不存在，避免缓存空用户。
var errUserCacheMiss = errors.New("user record absent")

func (r *cachedUserRepository) FindById(ctx context.Context, id uuid.UUID) (*model.User, error) {
	if ctx.Value(transactions.TxKey{}) != nil {
		return r.UserRepository.FindById(ctx, id)
	}
	// GetOrLoad 在查询数据库前固定标签版本，并发更新后的新版本不会读到旧查询的回填。
	dto, err := r.cache.GetOrLoad(
		ctx,
		"id:"+id.String(),
		r.cacheTTL,
		func(ctx context.Context) (userCacheDTO, error) {
			u, err := r.UserRepository.FindById(ctx, id)
			if err != nil {
				return userCacheDTO{}, err
			}
			if u == nil || u.ID == uuid.Nil {
				return userCacheDTO{}, errUserCacheMiss
			}
			return *r.toDTO(ctx, u), nil
		},
		"user:"+id.String(),
	)
	if errors.Is(err, errUserCacheMiss) {
		return &model.User{}, nil
	}
	if err != nil {
		return nil, err
	}
	return toDomain(&dto), nil
}

// invalidateProfile 在数据库写入成功后使缓存失效，缓存故障只影响资料展示。
func (r *cachedUserRepository) invalidateProfile(ctx context.Context, id uuid.UUID) {
	if err := r.cache.InvalidateTags(ctx, "user:"+id.String()); err != nil {
		logger.Warn(ctx, "用户资料缓存失效失败", logger.ErrorField(err))
	}
}

func (r *cachedUserRepository) UpdateWeChatBinding(ctx context.Context, u *model.User) error {
	if err := r.UserRepository.UpdateWeChatBinding(ctx, u); err != nil {
		return err
	}
	r.invalidateProfile(ctx, u.ID)
	return nil
}

func (r *cachedUserRepository) ChangeStatus(ctx context.Context, id uuid.UUID, status sharedVO.BinaryStatus) error {
	if err := r.UserRepository.ChangeStatus(ctx, id, status); err != nil {
		return err
	}
	r.invalidateProfile(ctx, id)
	return nil
}

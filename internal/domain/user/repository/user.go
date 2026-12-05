package repository

import (
	"context"

	"github.com/google/uuid"

	sharedVO "github.com/goairix/app/internal/domain/shared/valueobject"
	"github.com/goairix/app/internal/domain/user/model"
)

// UserRepository 用户仓储接口
type UserRepository interface {
	FindById(ctx context.Context, id uuid.UUID) (*model.User, error)
	FindByTelephone(ctx context.Context, telephone string) (*model.User, error)
	FindByUnionId(ctx context.Context, unionId string) (*model.User, error)
	FindByOpenId(ctx context.Context, platform, openId string) (*model.User, error)
	// Create 插入新用户，主键或唯一标识冲突时返回错误。
	Create(ctx context.Context, userInfo *model.User) error
	// UpdateWeChatBinding 仅更新手机号与小程序 OpenID 匹配的启用账号的微信绑定。
	UpdateWeChatBinding(ctx context.Context, userInfo *model.User) error
	// ChangeStatus 显式写入账号启用状态。
	ChangeStatus(ctx context.Context, id uuid.UUID, status sharedVO.BinaryStatus) error
	// IsEnabled 从持久化记录读取当前状态，账号不存在时返回错误。
	IsEnabled(ctx context.Context, id uuid.UUID) (bool, error)
}

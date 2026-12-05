package repository

import (
	"context"

	"github.com/goairix/app/internal/domain/permission/model"
	sharedVO "github.com/goairix/app/internal/domain/shared/valueobject"
)

// AdminRepository 管理员仓储
type AdminRepository interface {
	FindById(ctx context.Context, id uint64) (*model.Admin, error)
	FindByUsername(ctx context.Context, username sharedVO.Username) (*model.Admin, error)
	ExistsByUsername(ctx context.Context, username sharedVO.Username) (bool, error)
	// Save 创建账号或保存资料和权限，已有账号的密码通过 ChangePassword 单独修改。
	Save(ctx context.Context, admin *model.Admin) error
	ChangePassword(ctx context.Context, id uint64, password sharedVO.Password) error
}

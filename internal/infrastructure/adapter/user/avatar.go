package user

import (
	"context"

	"github.com/goairix/app/internal/domain/user/valueobject"
	"github.com/goairix/app/internal/infrastructure/pkg/storage"
)

// AvatarPaths 使用当前存储驱动转换登录响应、缓存及数据库中的头像地址。
type AvatarPaths struct {
	storage *storage.Storage
}

// NewAvatarPaths 复用应用在启动时初始化的存储实例。
func NewAvatarPaths(st *storage.Storage) *AvatarPaths {
	return &AvatarPaths{storage: st}
}

// PublicURL 先还原路径，使旧缓存中的完整 URL 也能按相同规则生成访问地址。
func (p *AvatarPaths) PublicURL(ctx context.Context, avatar valueobject.Avatar) string {
	if avatar.Value() == "" {
		return ""
	}
	return p.storage.FullUrl(ctx, p.storage.RelativePath(ctx, avatar.Value()))
}

// StoragePath 延续原有数据库格式，从驱动生成的访问地址还原持久化路径。
func (p *AvatarPaths) StoragePath(ctx context.Context, avatar valueobject.Avatar) string {
	return p.storage.RelativePath(ctx, p.PublicURL(ctx, avatar))
}

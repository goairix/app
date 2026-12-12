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

// PublicURL 先还原逻辑路径，再生成公开访问地址；未配置域名解析能力时回退为逻辑路径。
func (p *AvatarPaths) PublicURL(ctx context.Context, avatar valueobject.Avatar) string {
	raw := avatar.Value()
	if raw == "" {
		return ""
	}
	rel := p.relativePath(raw)
	if p.storage == nil {
		return rel
	}
	u, err := p.storage.URL(ctx, rel)
	if err != nil {
		return rel
	}
	return u
}

// StoragePath 延续原有数据库格式，从访问地址或相对路径还原持久化逻辑路径。
func (p *AvatarPaths) StoragePath(ctx context.Context, avatar valueobject.Avatar) string {
	return p.relativePath(p.PublicURL(ctx, avatar))
}

func (p *AvatarPaths) relativePath(raw string) string {
	if raw == "" || p.storage == nil {
		return raw
	}
	rel, err := p.storage.ParsePath(raw)
	if err != nil {
		return raw
	}
	return rel
}

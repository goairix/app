package file

import (
	"time"

	domainPort "github.com/goairix/app/internal/domain/file/port"
	"github.com/goairix/app/internal/domain/file/valueobject"
	infraConfig "github.com/goairix/app/internal/infrastructure/config"
)

// PolicyAdapter 文件上传策略端口适配器。
// 每次调用优先读取当前配置快照（支持热更新），未初始化配置时回退至默认策略。
type PolicyAdapter struct{}

// NewFilePolicyAdapter 创建文件上传策略适配器。
func NewFilePolicyAdapter() domainPort.FilePolicy {
	return &PolicyAdapter{}
}

func (a *PolicyAdapter) currentConfig() infraConfig.FileConfig {
	if cfg := infraConfig.Current(); cfg != nil {
		return cfg.File
	}
	return infraConfig.FileConfig{}
}

func (a *PolicyAdapter) Allow(mediaType valueobject.MediaType) ([]string, int64) {
	policy := a.currentConfig().EffectivePolicy()
	switch mediaType {
	case valueobject.MediaTypeImage:
		return policy.Image.AllowExts, policy.Image.MaxSize
	case valueobject.MediaTypeAudio:
		return policy.Audio.AllowExts, policy.Audio.MaxSize
	case valueobject.MediaTypeVideo:
		return policy.Video.AllowExts, policy.Video.MaxSize
	case valueobject.MediaTypeDocument:
		return policy.Document.AllowExts, policy.Document.MaxSize
	case valueobject.MediaTypeCompressed:
		return policy.Compressed.AllowExts, policy.Compressed.MaxSize
	default:
		return nil, 0
	}
}

func (a *PolicyAdapter) MaxUploadSize() int64 {
	policy := a.currentConfig().EffectivePolicy()
	return max(
		policy.Image.MaxSize,
		policy.Audio.MaxSize,
		policy.Video.MaxSize,
		policy.Document.MaxSize,
		policy.Compressed.MaxSize,
	)
}

func (a *PolicyAdapter) DirectUploadTicketTTL() time.Duration {
	return a.currentConfig().DirectUpload.EffectiveTicketTTL()
}

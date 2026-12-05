package file

import (
	domainPort "github.com/goairix/app/internal/domain/file/port"
	"github.com/goairix/app/internal/domain/file/valueobject"
	infraConfig "github.com/goairix/app/internal/infrastructure/config"
)

// PolicyAdapter 文件上传策略端口适配器
type PolicyAdapter struct{}

func NewFilePolicyAdapter() domainPort.FilePolicy {
	return &PolicyAdapter{}
}

func (a *PolicyAdapter) Allow(mediaType valueobject.MediaType) ([]string, int64) {
	allowed := &infraConfig.AmsFileAllow
	switch mediaType {
	case valueobject.MediaTypeImage:
		return allowed.Image.AllowMimeType, allowed.Image.AllowCapacitySize.ToInt()
	case valueobject.MediaTypeAudio:
		return allowed.Audio.AllowMimeType, allowed.Audio.AllowCapacitySize.ToInt()
	case valueobject.MediaTypeVideo:
		return allowed.Video.AllowMimeType, allowed.Video.AllowCapacitySize.ToInt()
	case valueobject.MediaTypeDocument:
		return allowed.Document.AllowMimeType, allowed.Document.AllowCapacitySize.ToInt()
	case valueobject.MediaTypeCompressed:
		return allowed.Compressed.AllowMimeType, allowed.Compressed.AllowCapacitySize.ToInt()
	default:
		return nil, 0
	}
}

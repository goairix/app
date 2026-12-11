package model

import (
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/goairix/app/internal/domain/file/errors"
	"github.com/goairix/app/internal/domain/file/valueobject"
)

// File 文件领域模型
type File struct {
	ID        uuid.UUID             `json:"id"`
	MediaType valueobject.MediaType `json:"media_type"`
	Name      valueobject.FileName  `json:"name"`
	NameIndex string                `json:"name_index"`
	Path      string                `json:"path"`
	Size      uint64                `json:"size"`
	Ext       string                `json:"ext"`
	MimeType  string                `json:"mime_type"`
	Status    uint8                 `json:"status"`
	CreatedAt time.Time             `json:"created_at"`
}

// NewFile 创建文件（不再依赖基础设施进行路径转换）
func NewFile(
	name string,
	ext string,
	path string,
	mimeType string,
	size uint64,
) *File {
	fileName := valueobject.FileName(name)
	return &File{
		Name:      fileName,
		NameIndex: fileName.NameIndex(),
		Path:      path,
		Ext:       ext,
		MimeType:  mimeType,
		Size:      size,
		Status:    1,
		MediaType: DetermineMediaType(ext, mimeType),
	}
}

func (f *File) Validate() error {
	if f == nil {
		return errors.ErrFileNotFound
	}
	if f.Path == "" {
		return errors.ErrFilePathEmpty
	}
	if err := f.Name.Validate(); err != nil {
		return err
	}
	return nil
}

// DetermineMediaType 根据扩展名和MIME类型确定媒体类型
func DetermineMediaType(ext, mimeType string) valueobject.MediaType {
	ext = strings.ToLower(strings.TrimLeft(ext, "."))
	switch ext {
	case "jpg", "jpeg", "png", "gif", "webp":
		return valueobject.MediaTypeImage
	case "mp4", "avi", "mov", "wmv", "flv":
		return valueobject.MediaTypeVideo
	case "mp3", "wav", "ogg", "m4a":
		return valueobject.MediaTypeAudio
	case "zip", "rar", "tar", "tgz", "tar.gz", "tbz2", "tbz", "gz":
		return valueobject.MediaTypeCompressed
	}

	switch {
	case strings.HasPrefix(mimeType, "image/"):
		return valueobject.MediaTypeImage
	case strings.HasPrefix(mimeType, "video/"):
		return valueobject.MediaTypeVideo
	case strings.HasPrefix(mimeType, "audio/"):
		return valueobject.MediaTypeAudio
	}

	// 默认为文档类型
	return valueobject.MediaTypeDocument
}

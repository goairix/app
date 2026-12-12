package model

import (
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/goairix/app/internal/domain/file/errors"
	"github.com/goairix/app/internal/domain/file/valueobject"
)

// File 文件领域模型。
// Path 始终表示不含域名、不含 SubPath 且无首尾斜杠的存储逻辑路径。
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

// UploadInput 描述与传输协议无关的普通文件上传输入。
// Size 必须为 >= 0 的精确字节数；调用方负责在上传结束后关闭底层读取流。
type UploadInput struct {
	Filename    string
	Size        int64
	ContentType string
	Body        io.Reader
}

// ByteRange 描述按字节范围读取文件的区间。
// 当 SuffixLength > 0 时表示 RFC 9110 后缀范围（读取末尾 SuffixLength 字节）；
// 否则从 Offset 开始读取 Length 字节（Length < 0 表示读取至文件末尾）。
type ByteRange struct {
	Offset       int64
	Length       int64
	SuffixLength int64
}

// NewFile 创建文件领域模型（仅保存逻辑存储路径）。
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

// Validate 校验文件领域模型的基本不变量。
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

// ExtractExtension 提取规范化后的小写文件扩展名（包含前导点号，支持 .tar.gz 等常见复合后缀）。
func ExtractExtension(filename string) string {
	lower := strings.ToLower(strings.TrimSpace(filename))
	for _, compound := range []string{".tar.gz", ".tar.bz2", ".tar.xz"} {
		if strings.HasSuffix(lower, compound) {
			return compound
		}
	}
	return strings.ToLower(filepath.Ext(lower))
}

// DetermineMediaType 根据扩展名和 MIME 类型确定媒体类型。
func DetermineMediaType(ext, mimeType string) valueobject.MediaType {
	ext = strings.ToLower(strings.TrimLeft(ext, "."))
	switch ext {
	case "jpg", "jpeg", "png", "gif", "bmp", "webp":
		return valueobject.MediaTypeImage
	case "mp4", "mpg", "avi", "wmv", "mov", "flv", "rmvb", "3gp", "m4v", "mkv":
		return valueobject.MediaTypeVideo
	case "mp3", "wav", "flac", "mid", "ogg", "m4a":
		return valueobject.MediaTypeAudio
	case "zip", "rar", "tar", "tgz", "tar.gz", "tar.bz2", "tar.xz", "tbz2", "tbz", "gz":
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

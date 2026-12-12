package response

import (
	"io"
	"time"

	"github.com/google/uuid"

	"github.com/goairix/app/internal/domain/file/model"
)

// FileResponse 文件响应。
// Path 为不含域名与签名的纯逻辑存储路径；URL 为可访问地址（公开地址或私有桶临时签名地址）。
type FileResponse struct {
	ID        uuid.UUID `json:"id"`
	Name      string    `json:"name"`
	NameIndex string    `json:"name_index"`
	Path      string    `json:"path"`
	URL       string    `json:"url"`
	Size      uint64    `json:"size"`
	Ext       string    `json:"ext"`
	MediaType uint8     `json:"media_type"`
	MimeType  string    `json:"mime_type"`
	Status    uint8     `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

// FromDomainModel 从领域模型与解析后的访问 URL 构建文件响应。
func (f *FileResponse) FromDomainModel(file *model.File, accessURL string) {
	f.ID = file.ID
	f.Name = file.Name.String()
	f.NameIndex = file.NameIndex
	f.Path = file.Path
	f.URL = accessURL
	f.Size = file.Size
	f.Ext = file.Ext
	f.MediaType = file.MediaType.ToInt()
	f.MimeType = file.MimeType
	f.Status = file.Status
	f.CreatedAt = file.CreatedAt
}

// FileListResponse 文件列表响应。
type FileListResponse struct {
	Total int64          `json:"total"`
	Items []FileResponse `json:"items"`
}

// FileDownloadResponse 文件流式下载响应（支持全量下载与 HTTP 206 Range 分段读取）。
// 调用方必须负责关闭 Body。
type FileDownloadResponse struct {
	File          FileResponse
	Body          io.ReadCloser
	ContentLength int64
	TotalSize     int64
	Offset        int64
	IsPartial     bool
}

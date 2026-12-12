package response

import (
	"time"

	"github.com/goairix/app/internal/domain/file/model"
)

// InitMultipartUploadResponse 初始化分片上传响应。
type InitMultipartUploadResponse struct {
	UploadId string `json:"upload_id"`
	Path     string `json:"path"`
	URL      string `json:"url"`
}

// Part 分片响应。
type Part struct {
	PartNumber int    `json:"part_number"`
	ETag       string `json:"etag"`
	Size       int64  `json:"size"`
}

// PartList 分片响应列表。
type PartList []Part

// PartListFormDomainModel 将领域分片列表转换为响应 DTO。
func PartListFormDomainModel(parts []model.Part) []Part {
	result := make([]Part, len(parts))
	for i, part := range parts {
		result[i] = Part{
			PartNumber: part.PartNumber,
			ETag:       part.ETag,
			Size:       part.Size,
		}
	}
	return result
}

// MultipartUploadStatusResponse 分片上传状态查询响应。
type MultipartUploadStatusResponse struct {
	Parts []Part `json:"parts"`
	Path  string `json:"path"`
	URL   string `json:"url"`
}

// InitDirectUploadResponse 客户端直传凭证响应。
type InitDirectUploadResponse struct {
	TicketID  string            `json:"ticket_id"`
	Path      string            `json:"path"`
	Mode      string            `json:"mode"`
	URL       string            `json:"url"`
	Method    string            `json:"method"`
	Fields    map[string]string `json:"fields,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	ExpiresAt time.Time         `json:"expires_at"`
}

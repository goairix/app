package command

import (
	"io"

	"github.com/goairix/app/internal/domain/file/model"
)

// UploadFileCommand 普通文件上传命令。
type UploadFileCommand struct {
	Filename    string
	Size        int64
	ContentType string
	Body        io.Reader
}

// UploadPartCommand 分片上传命令。
type UploadPartCommand struct {
	Path       string
	UploadID   string
	PartNumber int
	Size       int64
	Body       io.Reader
}

// InitDirectUploadCommand 初始化客户端直传命令。
type InitDirectUploadCommand struct {
	Filename string
	FileSize int64
	Mode     model.DirectUploadMode
}

// FileListQuery 文件列表分页查询命令。
type FileListQuery struct {
	MediaType uint8
	Keyword   string
	OrderBy   string
	OrderType string
	Page      int
	PageSize  int
}

// Part 已上传分片信息。
type Part struct {
	PartNumber int    `json:"part_number"`
	ETag       string `json:"etag"`
	Size       int64  `json:"size"`
}

// PartList 分片列表。
type PartList []Part

// ToDomainModel 将应用层分片列表转换为领域模型。
func (parts PartList) ToDomainModel() []model.Part {
	domainParts := make([]model.Part, len(parts))
	for i, part := range parts {
		domainParts[i] = model.Part{
			PartNumber: part.PartNumber,
			ETag:       part.ETag,
			Size:       part.Size,
		}
	}
	return domainParts
}

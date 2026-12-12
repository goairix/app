package file

import (
	"github.com/goairix/app/internal/application/file/dto/command"
)

// Part 文件分片
type Part struct {
	PartNumber int    `json:"part_number"`
	ETag       string `json:"etag"`
	Size       int64  `json:"size"`
}

// PartList 文件分片列表
type PartList []Part

// ToAppDTO 将 request dto 转换为应用层 dto。
func (parts PartList) ToAppDTO() []command.Part {
	domainParts := make([]command.Part, len(parts))
	for i, part := range parts {
		domainParts[i] = command.Part{
			PartNumber: part.PartNumber,
			ETag:       part.ETag,
			Size:       part.Size,
		}
	}
	return domainParts
}

// InitMultipartUploadReq 初始化分片上传请求体
type InitMultipartUploadReq struct {
	Filename string `json:"filename" form:"filename" binding:"required" msg:"请选择上传文件"`
	FileSize int64  `json:"file_size" form:"file_size" binding:"required" msg:"缺少文件大小"`
}

// CompleteMultipartUploadReq 完成分片上传请求
type CompleteMultipartUploadReq struct {
	UploadID string `json:"upload_id" binding:"required" msg:"缺少上传ID"`
	Parts    []Part `json:"parts" binding:"required,max=10000" msg:"缺少分片信息"`
}

// AbortMultipartUploadReq 取消分片上传请求体
type AbortMultipartUploadReq struct {
	UploadID string `json:"upload_id" binding:"required" msg:"缺少上传ID"`
}

// MultipartUploadStatusReq 查询分片上传状态请求体
type MultipartUploadStatusReq struct {
	UploadID string `json:"upload_id" binding:"required" msg:"缺少上传ID"`
}

// InitDirectUploadReq 初始化客户端直传请求体
type InitDirectUploadReq struct {
	Filename string `json:"filename" binding:"required" msg:"请选择上传文件"`
	FileSize int64  `json:"file_size" binding:"required,gt=0" msg:"缺少有效的文件大小"`
	Mode     string `json:"mode" binding:"omitempty,oneof=put post" msg:"直传模式仅支持 put 或 post"`
}

// ConfirmDirectUploadReq 确认客户端直传请求体
type ConfirmDirectUploadReq struct {
	TicketID string `json:"ticket_id" binding:"required" msg:"缺少直传凭证ID"`
}

// FileListReq 文件列表查询参数
type FileListReq struct {
	MediaType uint8  `form:"media_type"`
	Keyword   string `form:"keyword"`
	OrderBy   string `form:"order_by"`
	OrderType string `form:"order_type"`
	Page      int    `form:"page"`
	PageSize  int    `form:"page_size"`
}

// BatchDeleteFileReq 批量删除文件请求体
type BatchDeleteFileReq struct {
	IDs []string `json:"ids" binding:"required,min=1,max=100" msg:"请选择需要删除的文件"`
}

package model

import (
	"time"

	"github.com/google/uuid"
)

// DirectUploadMode 描述客户端直传对象存储的签名方式。
type DirectUploadMode string

const (
	// DirectUploadModePut 预签名 PUT URL 直传。
	DirectUploadModePut DirectUploadMode = "put"
	// DirectUploadModePost 基于 POST Policy 的 multipart/form-data 表单直传。
	DirectUploadModePost DirectUploadMode = "post"
)

// 客户端直传会话状态。
const (
	DirectUploadPending   uint8 = 1 // 待上传/待确认
	DirectUploadConfirmed uint8 = 2 // 已确认入库
	DirectUploadCanceled  uint8 = 3 // 已取消或已过期
)

// DirectUpload 描述一次客户端直传会话，用于服务端确认对象落库并防伪造。
type DirectUpload struct {
	ID        uuid.UUID
	TicketID  string
	FileName  string
	Path      string
	Size      uint64
	MimeType  string
	Ext       string
	Mode      DirectUploadMode
	Status    uint8
	ExpiresAt time.Time
	CreatedAt time.Time
}

// NewDirectUpload 创建一条待确认的客户端直传会话。
func NewDirectUpload(
	ticketID string,
	fileName string,
	path string,
	size uint64,
	mimeType string,
	ext string,
	mode DirectUploadMode,
	expiresAt time.Time,
) *DirectUpload {
	return &DirectUpload{
		TicketID:  ticketID,
		FileName:  fileName,
		Path:      path,
		Size:      size,
		MimeType:  mimeType,
		Ext:       ext,
		Mode:      mode,
		Status:    DirectUploadPending,
		ExpiresAt: expiresAt,
	}
}

// Expired 报告该直传凭证是否已经超过有效期。
func (d *DirectUpload) Expired(now time.Time) bool {
	return !d.ExpiresAt.IsZero() && !now.Before(d.ExpiresAt)
}

// Confirm 标记直传会话已确认入库。
func (d *DirectUpload) Confirm() {
	d.Status = DirectUploadConfirmed
}

// Cancel 标记直传会话已取消或失效。
func (d *DirectUpload) Cancel() {
	d.Status = DirectUploadCanceled
}

// DirectUploadCredential 描述返回给客户端执行直传的凭证信息。
type DirectUploadCredential struct {
	TicketID  string
	Path      string
	Mode      DirectUploadMode
	URL       string
	Method    string
	Fields    map[string]string
	Headers   map[string]string
	ExpiresAt time.Time
}

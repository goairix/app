package model

import (
	"time"

	"github.com/google/uuid"
)

// MultipartIdleTimeout bounds how long an upload can be resumed after its last activity.
const MultipartIdleTimeout = 24 * time.Hour

// MultipartPending identifies sessions that may still hold physical parts.
const MultipartPending uint8 = 1

// MultipartUpload 分片上传信息
type MultipartUpload struct {
	ID        uuid.UUID  `json:"id"`
	FileName  string     `json:"file_name"`
	Path      string     `json:"path"`
	Size      uint64     `json:"size"`
	MimeType  string     `json:"mime_type"`
	Ext       string     `json:"ext"`
	UploadID  string     `json:"upload_id"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"` // Nil for sessions created before leases were introduced.
	Status    uint8      `json:"status"`               // 1-进行中 2-已完成 3-已取消
	Parts     []*Part    `json:"parts"`
	CreatedAt time.Time  `json:"created_at"`
}

// Part 分片信息
type Part struct {
	PartNumber int
	ETag       string
	Size       int64
}

// NewMultipartUpload 创建分片上传
func NewMultipartUpload(
	fileName string,
	path string,
	size uint64,
	mimeType string,
	ext string,
	uploadId string,
) *MultipartUpload {
	m := &MultipartUpload{
		FileName: fileName,
		Path:     path,
		Size:     size,
		MimeType: mimeType,
		Ext:      ext,
		UploadID: uploadId,
		Status:   MultipartPending,
		Parts:    make([]*Part, 0),
	}
	m.Renew(time.Now())
	return m
}

// Renew extends the session after a successful part upload or status check.
func (m *MultipartUpload) Renew(now time.Time) {
	until := now.Add(MultipartIdleTimeout)
	m.ExpiresAt = &until
}

// Expired reports whether the lease has ended; a legacy session gets one grace period.
func (m *MultipartUpload) Expired(now time.Time) bool {
	return m.ExpiresAt != nil && !now.Before(*m.ExpiresAt)
}

// AddPart 添加分片
func (m *MultipartUpload) AddPart(partNumber int, etag string, size int64) {
	m.Parts = append(m.Parts, &Part{
		PartNumber: partNumber,
		ETag:       etag,
		Size:       size,
	})
}

// Complete 完成上传
func (m *MultipartUpload) Complete() {
	m.Status = 2
}

// Abort 取消上传
func (m *MultipartUpload) Abort() {
	m.Status = 3
}

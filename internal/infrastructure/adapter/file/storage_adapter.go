package file

import (
	"context"
	"errors"
	"io"

	"github.com/aliyun/aliyun-oss-go-sdk/oss"
	"github.com/aws/smithy-go"
	"github.com/goairix/fs"
	"github.com/huaweicloud/huaweicloud-sdk-go-obs/obs"
	"github.com/minio/minio-go/v7"
	cos "github.com/tencentyun/cos-go-sdk-v5"

	domainModel "github.com/goairix/app/internal/domain/file/model"
	domainPort "github.com/goairix/app/internal/domain/file/port"
	infraStorage "github.com/goairix/app/internal/infrastructure/pkg/storage"
)

// StorageAdapter 文件存储端口适配器
type StorageAdapter struct {
	st *infraStorage.Storage
}

func NewFileStorageAdapter(st *infraStorage.Storage) domainPort.FileStorage {
	return &StorageAdapter{st: st}
}

func (adapter *StorageAdapter) TypeByExtension(filePath string) string {
	return fs.TypeByExtension(filePath)
}

func (adapter *StorageAdapter) Upload(ctx context.Context, path string, r io.Reader, contentType string) error {
	return adapter.st.FileSystem().Uploader().Upload(
		ctx,
		path,
		r,
		fs.WithContentType(contentType),
	)
}

func (adapter *StorageAdapter) InitMultipartUpload(
	ctx context.Context,
	path string,
	contentType string,
) (string, error) {
	return adapter.st.FileSystem().Uploader().InitMultipartUpload(
		ctx,
		path,
		fs.WithContentType(contentType),
	)
}

func (adapter *StorageAdapter) AbortMultipartUpload(ctx context.Context, path, uploadId string) error {
	err := adapter.st.FileSystem().Uploader().AbortMultipartUpload(ctx, path, uploadId)
	if uploadAlreadyAborted(err) {
		return nil
	}
	return err
}

// uploadAlreadyAborted recognizes the provider's session-specific result. A missing
// bucket or an unavailable backend must preserve the SQL record for retry.
func uploadAlreadyAborted(err error) bool {
	const missing = "NoSuchUpload"
	// Match one cause at a time so a joined NoSuchUpload cannot hide another failure.
	for err != nil {
		switch e := err.(type) {
		case smithy.APIError:
			return e.ErrorCode() == missing
		case oss.ServiceError:
			return e.Code == missing
		case obs.ObsError:
			return e.Code == missing
		case minio.ErrorResponse:
			return e.Code == missing
		case *cos.ErrorResponse:
			return e.Code == missing
		case *cos.RetryError:
			if len(e.Errs) > 0 {
				return uploadAlreadyAborted(e.Errs[len(e.Errs)-1])
			}
		}
		err = errors.Unwrap(err)
	}
	return false
}

func (adapter *StorageAdapter) UploadPart(
	ctx context.Context,
	path string,
	uploadId string,
	partNumber int,
	r io.Reader,
) (string, error) {
	return adapter.st.FileSystem().Uploader().UploadPart(
		ctx,
		path,
		uploadId,
		partNumber,
		r,
	)
}

func (adapter *StorageAdapter) CompleteMultipartUpload(
	ctx context.Context,
	path string,
	uploadId string,
	parts []domainModel.Part,
) error {
	// 适配 domain.Part 到 fs.MultipartPart
	fsParts := make([]fs.MultipartPart, 0, len(parts))
	for _, p := range parts {
		fsParts = append(fsParts, fs.MultipartPart{
			PartNumber: p.PartNumber,
			ETag:       p.ETag,
			Size:       p.Size,
		})
	}
	return adapter.st.FileSystem().Uploader().CompleteMultipartUpload(ctx, path, uploadId, fsParts)
}

func (adapter *StorageAdapter) ListUploadedParts(
	ctx context.Context,
	path string,
	uploadId string,
) ([]domainModel.Part, error) {
	fsParts, err := adapter.st.FileSystem().Uploader().ListUploadedParts(ctx, path, uploadId)
	if err != nil {
		return nil, err
	}

	parts := make([]domainModel.Part, len(fsParts))
	for i, p := range fsParts {
		parts[i] = domainModel.Part{
			PartNumber: p.PartNumber,
			ETag:       p.ETag,
			Size:       p.Size,
		}
	}

	return parts, nil
}

func (adapter *StorageAdapter) FullURL(ctx context.Context, path string) string {
	return adapter.st.FullUrl(ctx, path)
}

func (adapter *StorageAdapter) RelativePath(ctx context.Context, path string) string {
	return adapter.st.RelativePath(ctx, path)
}

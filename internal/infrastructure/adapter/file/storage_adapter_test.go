package file

import (
	"errors"
	"fmt"
	"testing"

	"github.com/aliyun/aliyun-oss-go-sdk/oss"
	"github.com/aws/smithy-go"
	"github.com/huaweicloud/huaweicloud-sdk-go-obs/obs"
	"github.com/minio/minio-go/v7"
	"github.com/stretchr/testify/require"
	cos "github.com/tencentyun/cos-go-sdk-v5"
)

// A retry after the SQL commit failed may find that the first abort already succeeded.
func TestRepeatedCloudAbort(t *testing.T) {
	for _, err := range []error{
		oss.ServiceError{Code: "NoSuchUpload"}, &smithy.GenericAPIError{Code: "NoSuchUpload"},
		obs.ObsError{Code: "NoSuchUpload"}, minio.ErrorResponse{Code: "NoSuchUpload"},
		&cos.ErrorResponse{Code: "NoSuchUpload"},
	} {
		require.True(t, uploadAlreadyAborted(err))
	}
	missing := fmt.Errorf("abort: %w", minio.ErrorResponse{Code: "NoSuchUpload"})
	outage := errors.New("storage unavailable")
	require.True(t, uploadAlreadyAborted(missing))
	require.False(t, uploadAlreadyAborted(fmt.Errorf("abort: %w", errors.Join(missing, outage))))
	require.True(t, uploadAlreadyAborted(&cos.RetryError{Errs: []error{outage, missing}}))
	require.False(t, uploadAlreadyAborted(&cos.RetryError{Errs: []error{missing, outage}}))
	require.False(t, uploadAlreadyAborted(errors.New("NoSuchUpload in a proxy message")))
	require.False(t, uploadAlreadyAborted(fmt.Errorf("bucket: %w", minio.ErrorResponse{Code: "NoSuchBucket"})))
}

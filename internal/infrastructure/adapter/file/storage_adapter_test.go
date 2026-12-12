package file

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/goairix/fs/v2/memfs"
	"github.com/stretchr/testify/require"

	fileErrors "github.com/goairix/app/internal/domain/file/errors"
	domainModel "github.com/goairix/app/internal/domain/file/model"
	domainPort "github.com/goairix/app/internal/domain/file/port"
	infraStorage "github.com/goairix/app/internal/infrastructure/pkg/storage"
)

func TestStorageAdapterRoundTripAndCapabilities(t *testing.T) {
	mem := memfs.New(memfs.WithBaseURL("https://cdn.example.com"))
	st := infraStorage.New("memory", mem, infraStorage.WithCDNDomain("https://cdn.example.com"))
	t.Cleanup(func() { require.NoError(t, st.Close()) })
	adapter := NewFileStorageAdapter(st)

	ctx := t.Context()
	require.Equal(t, "image/png", adapter.InferContentType("a.png", ""))
	require.NoError(t, adapter.Upload(ctx, "docs/a.txt", strings.NewReader("hello world"), 11, "text/plain"))

	meta, err := adapter.Stat(ctx, "docs/a.txt")
	require.NoError(t, err)
	require.Equal(t, int64(11), meta.Size)

	rc, err := adapter.Open(ctx, "docs/a.txt", &domainModel.ByteRange{Offset: 6, Length: 5})
	require.NoError(t, err)
	body, err := io.ReadAll(rc)
	require.NoError(t, rc.Close())
	require.NoError(t, err)
	require.Equal(t, "world", string(body))

	_, err = adapter.Open(ctx, "docs/a.txt", &domainModel.ByteRange{Offset: 100, Length: 1})
	require.ErrorIs(t, err, fileErrors.ErrFileInvalidRange)

	_, err = adapter.Stat(ctx, "docs/missing.txt")
	require.ErrorIs(t, err, fileErrors.ErrFileNotFound)

	accessURL, err := adapter.AccessURL(ctx, "docs/a.txt", 5*time.Minute)
	require.NoError(t, err)
	require.Equal(t, "https://cdn.example.com/docs/a.txt", accessURL)

	parsed, err := adapter.ParsePath(accessURL)
	require.NoError(t, err)
	require.Equal(t, "docs/a.txt", parsed)

	// Direct upload capabilities on memfs.
	require.True(t, adapter.SupportsDirectUpload(domainModel.DirectUploadModePut))
	require.True(t, adapter.SupportsDirectUpload(domainModel.DirectUploadModePost))

	putURL, err := adapter.SignPutURL(ctx, "direct/a.txt", "text/plain", 5*time.Minute)
	require.NoError(t, err)
	require.Contains(t, putURL, "direct/a.txt")

	policy, err := adapter.SignPostPolicy(ctx, domainPort.PostPolicyRequest{
		Path:        "direct/b.txt",
		ContentType: "text/plain",
		MinSize:     1,
		MaxSize:     1024,
		Expires:     5 * time.Minute,
	})
	require.NoError(t, err)
	require.Equal(t, "POST", policy.Method)

	// Repeated abort on non-existent upload ID is idempotent.
	require.NoError(t, adapter.AbortMultipartUpload(ctx, "docs/a.txt", "missing-upload-id"))

	// Batch delete removes object.
	require.NoError(t, adapter.DeleteBatch(ctx, []string{"docs/a.txt"}))
	exists, err := st.FS().Exists(ctx, "docs/a.txt")
	require.NoError(t, err)
	require.False(t, exists)
}

func TestStorageAdapterNilStorageReturnsErrorsWithoutPanic(t *testing.T) {
	adapter := NewFileStorageAdapter(nil)
	ctx := t.Context()

	require.False(t, adapter.SupportsDirectUpload(domainModel.DirectUploadModePut))
	require.Error(t, adapter.Upload(ctx, "a.txt", strings.NewReader("x"), 1, "text/plain"))
	_, err := adapter.Open(ctx, "a.txt", nil)
	require.ErrorIs(t, err, fileErrors.ErrFileDownloadFailed)
	_, err = adapter.Stat(ctx, "a.txt")
	require.Error(t, err)
	require.Error(t, adapter.Delete(ctx, "a.txt"))
	require.Error(t, adapter.DeleteBatch(ctx, []string{"a.txt"}))
	_, err = adapter.AccessURL(ctx, "a.txt", time.Minute)
	require.Error(t, err)
	_, err = adapter.ParsePath("a.txt")
	require.Error(t, err)
	_, err = adapter.SignPutURL(ctx, "a.txt", "text/plain", time.Minute)
	require.ErrorIs(t, err, fileErrors.ErrDirectUploadUnsupported)
	_, err = adapter.SignPostPolicy(ctx, domainPort.PostPolicyRequest{Path: "a.txt"})
	require.ErrorIs(t, err, fileErrors.ErrDirectUploadUnsupported)
}

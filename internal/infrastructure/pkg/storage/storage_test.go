package storage_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/goairix/fs/v2"
	"github.com/goairix/fs/v2/driver/local"
	"github.com/google/uuid"
	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/goairix/app/internal/infrastructure/config"
	appredis "github.com/goairix/app/internal/infrastructure/pkg/redis"
	"github.com/goairix/app/internal/infrastructure/pkg/storage"
)

func TestOpenMemoryDriverCapabilitiesAndSub(t *testing.T) {
	cfg := &config.Config{}
	cfg.Storage.Driver = "memory"
	cfg.Storage.CdnDomain = "https://cdn.example.com"
	cfg.Storage.SignExpires = 10 * time.Minute
	cfg.Monitor.Enabled = new(false)

	st, err := storage.Open(cfg, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })

	caps := st.Capabilities()
	require.True(t, caps.MultipartUpload)
	require.True(t, caps.URLResolver)
	require.True(t, caps.URLSigner)
	require.True(t, caps.PostPolicy)
	require.True(t, caps.BatchDelete)
	require.True(t, caps.Tagging)
	require.False(t, caps.NativeFile)

	ctx := t.Context()
	require.NoError(t, fs.Upload(ctx, st.FS(), "docs/hello.txt", strings.NewReader("hello v2")))

	gotURL, err := st.URL(ctx, "docs/hello.txt")
	require.NoError(t, err)
	require.Equal(t, "https://cdn.example.com/docs/hello.txt", gotURL)

	parsed, err := st.ParsePath(gotURL)
	require.NoError(t, err)
	require.Equal(t, "docs/hello.txt", parsed)

	putURL, err := st.SignPutURL(ctx, "docs/upload.txt", fs.WithContentType("text/plain"))
	require.NoError(t, err)
	require.Contains(t, putURL, "docs/upload.txt")

	policy, err := st.SignPostPolicy(
		ctx,
		"docs/post.txt",
		fs.WithContentLengthRange(1, 1024),
		fs.WithContentType("text/plain"),
	)
	require.NoError(t, err)
	require.Equal(t, "POST", policy.Method)
	require.NotEmpty(t, policy.URL)

	// Sub-view closes independently without closing parent storage.
	sub, err := st.Sub("tenant-a")
	require.NoError(t, err)
	require.NoError(t, sub.FS().Put(ctx, "a.txt", strings.NewReader("tenant")))
	require.NoError(t, sub.Close())
	exists, err := st.FS().Exists(ctx, "tenant-a/a.txt")
	require.NoError(t, err)
	require.True(t, exists)
}

func TestOpenLocalDriverURLResolutionAndMultipart(t *testing.T) {
	cfg := &config.Config{}
	cfg.Storage.Driver = "local"
	cfg.Storage.Local.RootPath = t.TempDir()
	cfg.Storage.Local.StaticEnabled = true
	cfg.App.Domain = "https://files.example.com"
	cfg.Monitor.Enabled = new(false)

	st, err := storage.Open(cfg, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })

	caps := st.Capabilities()
	require.True(t, caps.MultipartUpload)
	require.True(t, caps.URLResolver)
	require.True(t, caps.BatchDelete)
	require.True(t, caps.NativeFile)
	require.False(t, caps.URLSigner)
	require.False(t, caps.PostPolicy)

	ctx := t.Context()
	mp, ok := st.MultipartUploader()
	require.True(t, ok)

	const objPath = "resources/test.txt"
	uploadID, err := mp.InitMultipart(ctx, objPath, fs.WithContentType("text/plain"))
	require.NoError(t, err)

	p1, err := mp.UploadPart(ctx, objPath, uploadID, 1, strings.NewReader("hello "), 6)
	require.NoError(t, err)
	p2, err := mp.UploadPart(ctx, objPath, uploadID, 2, strings.NewReader("v2"), 2)
	require.NoError(t, err)

	listed, err := mp.ListParts(ctx, objPath, uploadID)
	require.NoError(t, err)
	require.Len(t, listed, 2)

	require.NoError(t, mp.CompleteMultipart(ctx, objPath, uploadID, []fs.MultipartPart{p1, p2}))

	rc, err := st.FS().Get(ctx, objPath)
	require.NoError(t, err)
	body, err := io.ReadAll(rc)
	require.NoError(t, rc.Close())
	require.NoError(t, err)
	require.Equal(t, "hello v2", string(body))

	u, err := st.URL(ctx, objPath)
	require.NoError(t, err)
	require.Equal(t, "https://files.example.com/uploads/resources/test.txt", u)

	rel, err := st.ParsePath(u)
	require.NoError(t, err)
	require.Equal(t, objPath, rel)

	// Abort on a missing upload ID must be idempotent.
	require.NoError(t, mp.AbortMultipart(ctx, objPath, "non-existent-id"))
}

func TestOpenLocalDriverWithoutBaseURL(t *testing.T) {
	cfg := &config.Config{}
	cfg.Storage.Driver = "local"
	cfg.Storage.Local.RootPath = t.TempDir()
	cfg.Monitor.Enabled = new(false)

	st, err := storage.Open(cfg, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })

	require.False(t, st.Capabilities().URLResolver)
	_, err = st.URL(t.Context(), "docs/a.txt")
	require.ErrorIs(t, err, fs.ErrUnsupported)

	rel, err := st.ParsePath("https://legacy.example/portraits/u.png?token=old")
	require.NoError(t, err)
	require.Equal(t, "portraits/u.png", rel)
}

func TestOpenLocalRedisMultipartRoundTrip(t *testing.T) {
	addr := os.Getenv("APP_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("APP_TEST_REDIS_ADDR is unset")
	}
	r := goredis.NewClient(&goredis.Options{Addr: addr})
	t.Cleanup(func() { require.NoError(t, r.Close()) })
	var main appredis.Client = r

	prefix := "test:fs:mp:" + uuid.NewString() + ":"
	cfg := &config.Config{}
	cfg.Storage.Driver = "local"
	cfg.Storage.Local.RootPath = t.TempDir()
	cfg.Storage.Local.MultipartStorage = "redis"
	cfg.Storage.Local.MultipartKeyPrefix = prefix
	cfg.Monitor.Enabled = new(false)

	st, err := storage.Open(cfg, main)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })

	ctx := t.Context()
	mp, ok := st.MultipartUploader()
	require.True(t, ok)

	const objPath = "uploads/file.txt"
	id, err := mp.InitMultipart(ctx, objPath)
	require.NoError(t, err)
	defer func() { _ = mp.AbortMultipart(context.Background(), objPath, id) }()

	count, err := main.Exists(ctx, prefix+id).Result()
	require.NoError(t, err)
	require.EqualValues(t, 1, count)

	part, err := mp.UploadPart(ctx, objPath, id, 1, strings.NewReader("hello redis v2"), 14)
	require.NoError(t, err)
	require.NoError(t, mp.CompleteMultipart(ctx, objPath, id, []fs.MultipartPart{part}))

	rc, err := st.FS().Get(ctx, objPath)
	require.NoError(t, err)
	data, err := io.ReadAll(rc)
	require.NoError(t, rc.Close())
	require.NoError(t, err)
	require.Equal(t, "hello redis v2", string(data))

	count, err = main.Exists(ctx, prefix+id).Result()
	require.NoError(t, err)
	require.Zero(t, count)
}

func TestRedisMultipartStorageRejectsNilClientAndInvalidID(t *testing.T) {
	_, err := storage.NewRedisMultipartStorage(nil, "", 0)
	require.ErrorIs(t, err, fs.ErrInvalidArgument)

	var _ local.MultipartStorage = (*storage.RedisMultipartStorage)(nil)
}

func TestIsMultipartNotFound(t *testing.T) {
	notFoundUpload := fs.WrapPathError(
		"abort_multipart",
		"a.bin",
		fmt.Errorf("%w: NoSuchUpload", fs.ErrNotFound),
	)
	notFoundBucket := fs.WrapPathError(
		"abort_multipart",
		"a.bin",
		fmt.Errorf("%w: NoSuchBucket", fs.ErrNotFound),
	)
	outage := errors.New("storage unavailable")

	require.True(t, storage.IsMultipartNotFound(notFoundUpload))
	require.False(t, storage.IsMultipartNotFound(notFoundBucket))
	require.False(t, storage.IsMultipartNotFound(errors.New("NoSuchUpload in proxy text")))
	require.False(t, storage.IsMultipartNotFound(errors.Join(notFoundUpload, outage)))
	require.False(t, storage.IsMultipartNotFound(nil))
}

func TestOpenRejectsInvalidAccessModeAndDriver(t *testing.T) {
	cfg := &config.Config{}
	cfg.Storage.Driver = "s3"
	cfg.Storage.S3.AccessMode = "public-read-write"
	_, err := storage.Open(cfg, nil)
	require.ErrorIs(t, err, fs.ErrInvalidArgument)

	cfg.Storage.Driver = "invalid"
	_, err = storage.Open(cfg, nil)
	require.ErrorContains(t, err, "unknown storage driver")
}

func TestParsePathRespectsSubPathWithCDNDomain(t *testing.T) {
	for _, tc := range []struct {
		name      string
		cdnDomain string
		wantURL   string
		outside   string
	}{
		{
			name:      "host only CDN",
			cdnDomain: "https://cdn.example.com",
			wantURL:   "https://cdn.example.com/tenant-a/docs/hello.txt",
			outside:   "https://cdn.example.com/tenant-b/secret.txt",
		},
		{
			name:      "path prefixed CDN",
			cdnDomain: "https://cdn.example.com/static",
			wantURL:   "https://cdn.example.com/static/tenant-a/docs/hello.txt",
			outside:   "https://cdn.example.com/static/tenant-b/secret.txt",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Storage.Driver = "memory"
			cfg.Storage.SubPath = "tenant-a"
			cfg.Storage.CdnDomain = tc.cdnDomain
			cfg.Monitor.Enabled = new(false)

			st, err := storage.Open(cfg, nil)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, st.Close()) })

			u, err := st.URL(t.Context(), "docs/hello.txt")
			require.NoError(t, err)
			require.Equal(t, tc.wantURL, u)

			parsed, err := st.ParsePath(u)
			require.NoError(t, err)
			require.Equal(t, "docs/hello.txt", parsed)

			_, err = st.ParsePath(tc.outside)
			require.ErrorIs(t, err, fs.ErrInvalidArgument)
		})
	}
}

func TestWithInternalEndpointDerivesPublicDomain(t *testing.T) {
	cfg := &config.Config{}
	cfg.Storage.Driver = "tx_cos"
	cfg.Storage.TxCos.BucketURL = "https://pub-1250000000.cos.ap-guangzhou.myqcloud.com"
	cfg.Storage.TxCos.InternalEndpoint = "https://pub-1250000000.cos-internal.ap-guangzhou.myqcloud.com"
	cfg.Storage.TxCos.WithInternalEndpoint = true
	cfg.Storage.TxCos.AccessKey = "sid"
	cfg.Storage.TxCos.AccessSecret = "skey"
	cfg.Storage.TxCos.AccessMode = "public-read"
	cfg.Monitor.Enabled = new(false)

	st, err := storage.Open(cfg, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })

	require.Equal(t, "https://pub-1250000000.cos.ap-guangzhou.myqcloud.com", st.CdnDomain())
	u, err := st.URL(t.Context(), "docs/a.txt")
	require.NoError(t, err)
	require.Equal(t, "https://pub-1250000000.cos.ap-guangzhou.myqcloud.com/docs/a.txt", u)
}

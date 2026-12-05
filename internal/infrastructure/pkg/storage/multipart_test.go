package storage_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/fs"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/goairix/app/internal/infrastructure/config"
	appredis "github.com/goairix/app/internal/infrastructure/pkg/redis"
	"github.com/goairix/app/internal/infrastructure/pkg/storage"
)

func TestResumeLegacyRedisMultipartUpload(t *testing.T) {
	addr := os.Getenv("APP_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("APP_TEST_REDIS_ADDR is unset")
	}
	ctx := t.Context()
	client := redis.NewClient(&redis.Options{Addr: addr})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	root := t.TempDir()
	cfg := &config.Config{}
	cfg.Storage.Driver = "local"
	cfg.Storage.Local.RootPath = root
	cfg.Storage.Local.MultipartStorage = "redis"
	instance, err := storage.Open(cfg, client)
	require.NoError(t, err)
	id, path := uuid.NewString(), "uploads/legacy.txt"
	part := filepath.Join(root, "old-part")
	require.NoError(t, os.WriteFile(part, []byte("before "), 0600))
	// 用旧版本写入的 JSON 和 Redis key 模拟升级前已完成的第一个分片。
	manifest := fmt.Sprintf(`{"path":%q,"upload_id":%q,"parts":{"1":%q},"create_time":""}`, path, id, part)
	key := "fs:multipart:" + id
	require.NoError(t, client.Set(ctx, key, manifest, 0).Err())
	t.Cleanup(func() { require.NoError(t, client.Del(context.Background(), key).Err()) })
	u := instance.FileSystem().Uploader()
	defer func() { require.NoError(t, u.AbortMultipartUpload(ctx, path, id)) }()
	_, err = u.UploadPart(ctx, path, id, 2, strings.NewReader("after"))
	require.NoError(t, err)
	parts, err := u.ListUploadedParts(ctx, path, id)
	require.NoError(t, err)
	require.Len(t, parts, 2)
	require.NoError(t, u.CompleteMultipartUpload(ctx, path, id, parts))
	content, err := os.ReadFile(filepath.Join(root, path))
	require.NoError(t, err)
	require.Equal(t, "before after", string(content))
	require.NoFileExists(t, part)
	count, err := client.Exists(ctx, key).Result()
	require.NoError(t, err)
	require.Zero(t, count)
}

func TestOptionalLocalStorageRoundTrip(t *testing.T) {
	for _, state := range []string{"file", "redis"} {
		t.Run(state, func(t *testing.T) {
			var main appredis.Client
			if state == "redis" {
				addr := os.Getenv("APP_TEST_REDIS_ADDR")
				if addr == "" {
					t.Skip("APP_TEST_REDIS_ADDR is unset")
				}
				r := redis.NewClient(&redis.Options{Addr: addr})
				t.Cleanup(func() { require.NoError(t, r.Close()) })
				main = r
			}
			cfg := &config.Config{}
			cfg.Storage.Driver = "local"
			cfg.Storage.Local.RootPath = t.TempDir()
			cfg.Storage.Local.MultipartStorage = state
			s, err := storage.Open(cfg, main)
			require.NoError(t, err)
			u := s.FileSystem().Uploader()
			const path = "uploads/file.txt"
			id, err := u.InitMultipartUpload(t.Context(), path)
			require.NoError(t, err)
			defer func() { require.NoError(t, u.AbortMultipartUpload(t.Context(), path, id)) }()
			if main != nil {
				count, err := main.Exists(t.Context(), "fs:multipart:"+id).Result()
				require.NoError(t, err)
				require.EqualValues(t, 1, count)
			}
			tag, err := u.UploadPart(
				t.Context(),
				path,
				id,
				1,
				strings.NewReader("hello storage"),
			)
			require.NoError(t, err)
			parts := []fs.MultipartPart{{
				PartNumber: 1,
				ETag:       tag,
			}}
			require.NoError(t, u.CompleteMultipartUpload(t.Context(), path, id, parts))
			file, err := s.FileSystem().Open(t.Context(), path)
			require.NoError(t, err)
			defer func() { require.NoError(t, file.Close()) }()
			data, err := io.ReadAll(file)
			require.NoError(t, err)
			require.Equal(t, "hello storage", string(data))
			if main != nil {
				count, err := main.Exists(t.Context(), "fs:multipart:"+id).Result()
				require.NoError(t, err)
				require.Zero(t, count)
			}
		})
	}
}

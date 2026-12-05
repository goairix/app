package storage_test

import (
	"io"
	"os"
	"strings"
	"testing"

	"github.com/goairix/app/internal/infrastructure/config"
	appredis "github.com/goairix/app/internal/infrastructure/pkg/redis"
	"github.com/goairix/app/internal/infrastructure/pkg/storage"
	"github.com/goairix/fs"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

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
			cfg.Storage.Driver, cfg.Storage.Local.RootPath, cfg.Storage.Local.MultipartStorage = "local", t.TempDir(), state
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
			tag, err := u.UploadPart(t.Context(), path, id, 1, strings.NewReader("hello storage"))
			require.NoError(t, err)
			require.NoError(t, u.CompleteMultipartUpload(t.Context(), path, id, []fs.MultipartPart{{PartNumber: 1, ETag: tag}}))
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

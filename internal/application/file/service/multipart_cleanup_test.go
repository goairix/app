package service_test

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdkredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/goairix/app/internal/application/file/service"
	"github.com/goairix/app/internal/domain/file/model"
	domainService "github.com/goairix/app/internal/domain/file/service"
	fileadapter "github.com/goairix/app/internal/infrastructure/adapter/file"
	"github.com/goairix/app/internal/infrastructure/config"
	filerepo "github.com/goairix/app/internal/infrastructure/persistence/repository/file"
	"github.com/goairix/app/internal/infrastructure/persistence/transactions"
	appredis "github.com/goairix/app/internal/infrastructure/pkg/redis"
	"github.com/goairix/app/internal/infrastructure/pkg/storage"
)

// Exercise the SQL lease and actual disk cleanup together, including an interrupted abort.
func TestExpiredMultipartCleanup(t *testing.T) {
	for _, state := range []string{"file", "redis"} {
		t.Run(state, func(t *testing.T) { testExpiredMultipartCleanup(t, state) })
	}
}

func testExpiredMultipartCleanup(t *testing.T, state string) {
	dsn := os.Getenv("APP_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires APP_TEST_POSTGRES_DSN")
	}
	db, err := gorm.Open(postgres.Open(dsn))
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	require.NoError(t, db.Exec(`CREATE TEMP TABLE files_multipart_uploads (
		id uuid PRIMARY KEY DEFAULT gen_random_uuid(), upload_id text UNIQUE NOT NULL, file_name text, path text,
		size bigint, mime_type text, ext text, status smallint, expires_at timestamp with time zone,
		created_at timestamp, updated_at timestamp)`).Error)
	cfg := &config.Config{}
	cfg.Storage.Driver, cfg.Storage.Local.RootPath = "local", t.TempDir()
	cfg.Storage.Local.MultipartStorage = state
	var client appredis.Client
	if state == "redis" {
		addr := os.Getenv("APP_TEST_REDIS_ADDR")
		if addr == "" {
			t.Skip("requires APP_TEST_REDIS_ADDR")
		}
		r := sdkredis.NewClient(&sdkredis.Options{Addr: addr})
		t.Cleanup(func() { _ = r.Close() })
		client = r
	}
	disk, err := storage.Open(cfg, client)
	require.NoError(t, err)
	tx := transactions.NewGormTransactionManager(db)
	repo := filerepo.NewUploaderRepository(tx)
	files := fileadapter.NewFileStorageAdapter(disk)
	domain := domainService.NewUploaderDomainService(
		nil,
		files,
		fileadapter.NewFilePolicyAdapter(),
	)
	app := service.NewUploaderApplicationService(
		domain,
		nil,
		tx,
		nil,
		repo,
		files,
	)
	ctx := t.Context()
	create := func() (string, string) {
		id, err := files.InitMultipartUpload(ctx, "doc", "text/plain")
		require.NoError(t, err)
		upload := model.NewMultipartUpload(
			"doc",
			"doc",
			4,
			"text/plain",
			"txt",
			id,
		)
		require.NoError(t, repo.CreateMultipartUpload(ctx, upload))
		part, err := files.UploadPart(
			ctx,
			"doc",
			id,
			1,
			strings.NewReader("data"),
		)
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = os.RemoveAll(part)
			_ = files.AbortMultipartUpload(context.Background(), "doc", id)
		})
		return id, part
	}
	expired, part := create()
	active, activePart := create()
	legacy, legacyPart := create()
	require.NoError(
		t,
		db.Exec(
			"UPDATE files_multipart_uploads SET expires_at=? WHERE upload_id=?",
			time.Now().Add(-time.Hour),
			expired,
		).Error,
	)
	require.NoError(
		t,
		db.Exec("UPDATE files_multipart_uploads SET expires_at=NULL WHERE upload_id=?", legacy).Error,
	)
	// A request arriving after expiry cannot resurrect a failed or partially cleaned upload.
	_, err = app.MultipartUploadStatus(ctx, expired)
	require.Error(t, err)
	// Both reading progress and replacing a part renew a live session.
	for _, write := range []bool{false, true} {
		require.NoError(
			t,
			db.Exec(
				"UPDATE files_multipart_uploads SET expires_at=? WHERE upload_id=?",
				time.Now().Add(time.Minute),
				active,
			).Error,
		)
		if write {
			var body bytes.Buffer
			w := multipart.NewWriter(&body)
			f, err := w.CreateFormFile("file", "part")
			require.NoError(t, err)
			_, err = f.Write([]byte("updated"))
			require.NoError(t, err)
			require.NoError(t, w.Close())
			req := httptest.NewRequest("POST", "/", &body)
			req.Header.Set("Content-Type", w.FormDataContentType())
			require.NoError(t, req.ParseMultipartForm(1024))
			_, err = app.UploadPart(
				ctx,
				"doc",
				active,
				1,
				req.MultipartForm.File["file"][0],
			)
			require.NoError(t, err)
			got, err := os.ReadFile(activePart)
			require.NoError(t, err)
			require.Equal(t, "updated", string(got))
		} else {
			status, err := app.MultipartUploadStatus(ctx, active)
			require.NoError(t, err)
			require.Len(t, status.Parts, 1)
		}
		var expires time.Time
		require.NoError(
			t,
			db.Raw(
				"SELECT expires_at FROM files_multipart_uploads WHERE upload_id=?",
				active,
			).Scan(&expires).Error,
		)
		require.WithinDuration(
			t,
			time.Now().Add(24*time.Hour),
			expires,
			time.Minute,
		)
	}
	require.NoError(t, os.Remove(part))
	require.NoError(t, os.Mkdir(part, 0700))
	block := filepath.Join(part, "busy")
	require.NoError(t, os.WriteFile(block, nil, 0600))
	require.Error(t, app.CleanupExpiredMultipartUploads(ctx))
	var count int64
	require.NoError(t, db.Table("files_multipart_uploads").Count(&count).Error)
	require.EqualValues(t, 3, count)
	require.NoError(t, os.Remove(block))
	require.NoError(t, app.CleanupExpiredMultipartUploads(ctx))
	require.NoDirExists(t, part)
	if client != nil {
		require.EqualValues(t, 0, client.Exists(ctx, "fs:multipart:"+expired).Val())
		require.EqualValues(t, 1, client.Exists(ctx, "fs:multipart:"+active).Val())
	}
	require.NoError(
		t,
		db.Table("files_multipart_uploads").
			Where("upload_id IN ? AND expires_at > ?", []string{active, legacy}, time.Now()).
			Count(&count).Error,
	)
	require.EqualValues(t, 2, count)
	require.NoError(t, db.Table("files_multipart_uploads").Where("upload_id=?", expired).Count(&count).Error)
	require.Zero(t, count)
	require.FileExists(t, activePart)
	require.FileExists(t, legacyPart)
}

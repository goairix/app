package service_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	sdkredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/goairix/app/internal/application/file/dto/command"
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

// Exercise the SQL lease and fs/v2 local multipart cleanup together.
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
	cfg.Monitor.Enabled = new(false)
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
	t.Cleanup(func() { require.NoError(t, disk.Close()) })
	tx := transactions.NewGormTransactionManager(db)
	repo := filerepo.NewUploaderRepository(tx)
	directRepo := filerepo.NewDirectUploadRepository(tx)
	files := fileadapter.NewFileStorageAdapter(disk)
	policy := fileadapter.NewFilePolicyAdapter()
	domain := domainService.NewUploaderDomainService(
		nil,
		files,
		policy,
	)
	app := service.NewUploaderApplicationService(
		domain,
		nil,
		tx,
		nil,
		repo,
		directRepo,
		files,
		files,
		policy,
	)
	ctx := t.Context()
	create := func() string {
		id, ierr := files.InitMultipartUpload(ctx, "doc", "text/plain")
		require.NoError(t, ierr)
		upload := model.NewMultipartUpload(
			"doc",
			"doc",
			4,
			"text/plain",
			".txt",
			id,
		)
		require.NoError(t, repo.CreateMultipartUpload(ctx, upload))
		_, uerr := files.UploadPart(
			ctx,
			"doc",
			id,
			1,
			strings.NewReader("data"),
			4,
		)
		require.NoError(t, uerr)
		t.Cleanup(func() {
			_ = files.AbortMultipartUpload(context.Background(), "doc", id)
		})
		return id
	}
	expired := create()
	active := create()
	legacy := create()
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
	// A request arriving after expiry cannot resurrect an expired upload.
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
			part, uerr := app.UploadPart(ctx, command.UploadPartCommand{
				Path:       "doc",
				UploadID:   active,
				PartNumber: 1,
				Size:       7,
				Body:       strings.NewReader("updated"),
			})
			require.NoError(t, uerr)
			require.Equal(t, int64(7), part.Size)
		} else {
			status, serr := app.MultipartUploadStatus(ctx, active)
			require.NoError(t, serr)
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
	require.NoError(t, app.CleanupExpiredMultipartUploads(ctx))
	if client != nil {
		require.EqualValues(t, 0, client.Exists(ctx, "fs:multipart:"+expired).Val())
		require.EqualValues(t, 1, client.Exists(ctx, "fs:multipart:"+active).Val())
	}
	var count int64
	require.NoError(
		t,
		db.Table("files_multipart_uploads").
			Where("upload_id IN ? AND expires_at > ?", []string{active, legacy}, time.Now()).
			Count(&count).Error,
	)
	require.EqualValues(t, 2, count)
	require.NoError(t, db.Table("files_multipart_uploads").Where("upload_id=?", expired).Count(&count).Error)
	require.Zero(t, count)
}

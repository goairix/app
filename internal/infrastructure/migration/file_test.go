package migration

import (
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/goairix/app/internal/infrastructure/persistence/entity/file"
)

func TestMultipartExpiryMigrationPreservesExistingUploads(t *testing.T) {
	dsn := os.Getenv("APP_TEST_MIGRATION_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires APP_TEST_MIGRATION_POSTGRES_DSN")
	}
	db, err := gorm.Open(postgres.Open(dsn))
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	tx := db.WithContext(t.Context()).Begin()
	require.NoError(t, tx.Error)
	defer func() { require.NoError(t, tx.Rollback().Error) }()
	// Keep the pre-upgrade table and all migration DDL inside a private transaction.
	schema := `"upload_test_` + uuid.NewString() + `"`
	require.NoError(t, tx.Exec("CREATE SCHEMA "+schema).Error)
	require.NoError(t, tx.Exec("SET LOCAL search_path TO "+schema).Error)
	require.NoError(t, tx.Exec("CREATE TABLE files_multipart_uploads (upload_id text PRIMARY KEY, status smallint NOT NULL)").Error)
	require.NoError(t, tx.Exec("INSERT INTO files_multipart_uploads VALUES ('legacy', 1)").Error)

	step := fileMigrations[1]
	require.NoError(t, step.Migrate(tx))
	require.NoError(t, step.Migrate(tx))
	require.True(t, tx.Migrator().HasIndex(&file.MultipartUpload{}, "file_mu_expiry_idx"))
	var preserved int
	require.NoError(t, tx.Raw("SELECT count(*) FROM files_multipart_uploads WHERE upload_id='legacy' AND status=1 AND expires_at IS NULL").Scan(&preserved).Error)
	require.Equal(t, 1, preserved)
	require.NoError(t, step.Rollback(tx))
	require.False(t, tx.Migrator().HasColumn(&file.MultipartUpload{}, "ExpiresAt"))
	require.NoError(t, tx.Raw("SELECT count(*) FROM files_multipart_uploads WHERE upload_id='legacy' AND status=1").Scan(&preserved).Error)
	require.Equal(t, 1, preserved)
}

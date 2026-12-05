package permission

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/goairix/app/internal/domain/permission/model"
	sharedVO "github.com/goairix/app/internal/domain/shared/valueobject"
	"github.com/goairix/app/internal/infrastructure/persistence/transactions"
)

// TestAdminSave 在临时表上验证创建、撤销权限和重复保存，覆盖零值的实际 SQL 行为。
func TestAdminSave(t *testing.T) {
	dsn := os.Getenv("APP_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set APP_TEST_POSTGRES_DSN to exercise PostgreSQL persistence")
	}
	db, err := gorm.Open(postgres.Open(dsn))
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	tx := db.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { require.NoError(t, tx.Rollback().Error) })
	require.NoError(t, tx.Exec(`CREATE TEMP TABLE ams_admin (
		id bigserial PRIMARY KEY, username text UNIQUE, safe_password text NOT NULL,
		real_name text, telephone text, remark text, is_super smallint NOT NULL,
		status smallint NOT NULL, created_at timestamp NOT NULL, updated_at timestamp NOT NULL
	) ON COMMIT DROP`).Error)
	repo := NewAdminRepository(transactions.NewGormTransactionManager(tx))
	ctx := t.Context()
	username, err := sharedVO.NewUsername("review_admin")
	require.NoError(t, err)
	password, err := sharedVO.NewPassword("Review-Password-2026")
	require.NoError(t, err)
	admin := &model.Admin{
		Username:     username,
		SafePassword: password,
		Status:       sharedVO.BinaryStatusTrue,
		IsSuper:      sharedVO.BinaryStatusTrue,
	}
	require.NoError(t, repo.Save(ctx, admin))
	require.NotZero(t, admin.ID)
	created, err := repo.FindByUsername(ctx, username)
	require.NoError(t, err)
	require.True(t, created.Status.Bool())
	require.True(t, created.IsSuper.Bool())
	require.Equal(t, password.Value(), created.SafePassword.Value())

	admin.Status = sharedVO.BinaryStatusFalse
	admin.IsSuper = sharedVO.BinaryStatusFalse
	newPassword, err := sharedVO.NewPassword("Changed-Password-2026")
	require.NoError(t, err)
	require.NoError(t, repo.ChangePassword(ctx, admin.ID, newPassword))
	require.NoError(t, repo.Save(ctx, admin))
	require.NoError(t, repo.Save(ctx, admin))
	updated, err := repo.FindById(ctx, admin.ID)
	require.NoError(t, err)
	require.False(t, updated.Status.Bool())
	require.False(t, updated.IsSuper.Bool())
	require.Equal(t, newPassword.Value(), updated.SafePassword.Value())

	admin.ID++
	require.ErrorIs(t, repo.Save(ctx, admin), gorm.ErrRecordNotFound)
}

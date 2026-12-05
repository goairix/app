package cache

import (
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	passportVO "github.com/goairix/app/internal/domain/passport/valueobject"
	sharedVO "github.com/goairix/app/internal/domain/shared/valueobject"
	userErrors "github.com/goairix/app/internal/domain/user/errors"
	"github.com/goairix/app/internal/domain/user/model"
	"github.com/goairix/app/internal/domain/user/valueobject"
	userAdapter "github.com/goairix/app/internal/infrastructure/adapter/user"
	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/persistence/cache/driver"
	"github.com/goairix/app/internal/infrastructure/persistence/transactions"
	"github.com/goairix/app/internal/infrastructure/pkg/storage"
)

func TestAccountWritesAndLoginLookupsAcrossInstances(t *testing.T) {
	dsn := os.Getenv("APP_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set APP_TEST_POSTGRES_DSN to run against PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open(dsn))
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	// 同一连接只使用临时表，不访问环境中已有的 users 表。
	pool.SetMaxOpenConns(1)
	require.NoError(t, db.Exec(`CREATE TEMP TABLE users (
		id uuid PRIMARY KEY, telephone text NOT NULL UNIQUE, wx_union_id text NOT NULL,
		wx_mini_program_openid text NOT NULL UNIQUE, wx_official_openid text NOT NULL,
		nickname text NOT NULL, avatar text NOT NULL, status smallint NOT NULL,
		created_at timestamp NOT NULL, updated_at timestamp NOT NULL)`).Error)

	cfg := &config.Config{}
	cfg.Storage.Driver = "local"
	cfg.Storage.Local.RootPath = t.TempDir()
	previous := config.Current()
	config.Publish(cfg)
	t.Cleanup(func() { config.Publish(previous) })
	st, err := storage.Init(cfg)
	require.NoError(t, err)
	tm := transactions.NewGormTransactionManager(db)
	paths := userAdapter.NewAvatarPaths(st)
	profiles := driver.NewMemoryCache()
	t.Cleanup(func() { require.NoError(t, profiles.Close()) })
	writer, reader := NewCachedUserRepository(tm, paths, profiles), NewCachedUserRepository(tm, paths, profiles)
	tel, err := sharedVO.NewTelephone("13800138000")
	require.NoError(t, err)
	mini, err := valueobject.NewWxMiniProgramOpenID("mini")
	require.NoError(t, err)
	official, err := valueobject.NewWxOfficialOpenID("official")
	require.NoError(t, err)
	union, err := valueobject.NewWxUnionID("old-union")
	require.NoError(t, err)
	avatar, err := valueobject.NewAvatar("profile.png")
	require.NoError(t, err)
	u, err := model.NewUser(tel, union, mini, avatar, "name")
	require.NoError(t, err)
	u.WxOfficialOpenID = official
	ctx := t.Context()
	id := u.ID
	require.NoError(t, writer.Create(ctx, u))
	require.Equal(t, id, u.ID)
	require.Error(t, writer.Create(ctx, u))
	warmed, err := reader.FindById(ctx, id)
	require.NoError(t, err)
	require.True(t, warmed.Status.Bool())
	old, err := reader.FindByUnionId(ctx, "old-union")
	require.NoError(t, err)
	require.Equal(t, id, old.ID)

	// 过期的资料与状态不能覆盖更新后的行。身份变更在两个实例都立即生效。
	stale := *warmed
	stale.Status = sharedVO.BinaryStatusFalse
	stale.Nickname = "stale"
	stale.Avatar, _ = valueobject.NewAvatar("stale-avatar")
	stale.WxOfficialOpenID, _ = valueobject.NewWxOfficialOpenID("stale-official")
	stale.WxUnionID, _ = valueobject.NewWxUnionID("new-union")
	require.NoError(t, writer.UpdateWeChatBinding(ctx, &stale))
	stale.WxUnionID, _ = valueobject.NewWxUnionID("")
	require.NoError(t, writer.UpdateWeChatBinding(ctx, &stale))
	old, err = reader.FindByUnionId(ctx, "old-union")
	require.NoError(t, err)
	require.Equal(t, uuid.Nil, old.ID)
	current, err := reader.FindByUnionId(ctx, "new-union")
	require.NoError(t, err)
	require.Equal(t, id, current.ID)
	require.Equal(t, "name", current.Nickname)
	require.Equal(t, avatar, current.Avatar)
	require.True(t, current.Status.Bool())
	require.Equal(t, official, current.WxOfficialOpenID)
	wrongTel := *current
	wrongTel.Telephone, _ = sharedVO.NewTelephone("13800138001")
	require.ErrorIs(
		t,
		writer.UpdateWeChatBinding(ctx, &wrongTel),
		userErrors.ErrUserTelephoneBound,
	)
	wrongOpenID := *current
	wrongOpenID.WxMiniProgramOpenID, _ = valueobject.NewWxMiniProgramOpenID("other")
	require.ErrorIs(
		t,
		writer.UpdateWeChatBinding(ctx, &wrongOpenID),
		userErrors.ErrUserTelephoneBound,
	)

	require.NoError(t, writer.ChangeStatus(ctx, id, sharedVO.BinaryStatusFalse))
	require.ErrorIs(
		t,
		reader.UpdateWeChatBinding(ctx, warmed),
		userErrors.ErrUserDisabled,
	)
	enabled, err := reader.IsEnabled(ctx, id)
	require.NoError(t, err)
	require.False(t, enabled)
	for platform, openID := range map[string]string{
		passportVO.PlatformWxMinioProgram.String(): mini.Value(),
		passportVO.PlatformWxOfficial.String():     official.Value(),
	} {
		found, err := reader.FindByOpenId(ctx, platform, openID)
		require.NoError(t, err)
		require.Equal(t, id, found.ID)
		require.False(t, found.Status.Bool())
	}
	byPhone, err := reader.FindByTelephone(ctx, tel.Value())
	require.NoError(t, err)
	require.Equal(t, id, byPhone.ID)
	require.False(t, byPhone.Status.Bool())
	require.NoError(t, writer.ChangeStatus(ctx, id, sharedVO.BinaryStatusTrue))
	enabled, err = reader.IsEnabled(ctx, id)
	require.NoError(t, err)
	require.True(t, enabled)
	// 外部同步更改 OpenID 后，两种平台的旧索引都不能继续解析为当前账号。
	require.NoError(
		t,
		db.Exec(
			`UPDATE users SET wx_mini_program_openid = ?, wx_official_openid = ? WHERE id = ?`,
			"new-mini",
			"new-official",
			id,
		).Error,
	)
	for _, lookup := range []struct{ platform, oldID, newID string }{
		{
			passportVO.PlatformWxMinioProgram.String(),
			mini.Value(),
			"new-mini",
		},
		{
			passportVO.PlatformWxOfficial.String(),
			official.Value(),
			"new-official",
		},
	} {
		old, err := reader.FindByOpenId(ctx, lookup.platform, lookup.oldID)
		require.NoError(t, err)
		require.Equal(t, uuid.Nil, old.ID)
		found, err := reader.FindByOpenId(ctx, lookup.platform, lookup.newID)
		require.NoError(t, err)
		require.Equal(t, id, found.ID)
	}
	require.ErrorIs(
		t,
		writer.UpdateWeChatBinding(ctx, warmed),
		userErrors.ErrUserTelephoneBound,
	)
	missing := uuid.New()
	require.ErrorIs(
		t,
		writer.ChangeStatus(ctx, missing, sharedVO.BinaryStatusFalse),
		userErrors.ErrUserNotFound,
	)
	enabled, err = reader.IsEnabled(ctx, missing)
	require.ErrorIs(t, err, userErrors.ErrUserNotFound)
	require.False(t, enabled)
}

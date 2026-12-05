package user

import (
	"testing"

	"github.com/stretchr/testify/require"

	userAdapter "github.com/goairix/app/internal/infrastructure/adapter/user"
	"github.com/goairix/app/internal/infrastructure/config"
	entity "github.com/goairix/app/internal/infrastructure/persistence/entity/user"
	"github.com/goairix/app/internal/infrastructure/pkg/storage"
)

func TestAvatarDatabaseRoundTripWithoutCDN(t *testing.T) {
	cfg := &config.Config{}
	cfg.Storage.Driver = "local"
	cfg.Storage.Local.RootPath = t.TempDir()
	st, err := storage.Init(cfg)
	require.NoError(t, err)
	repo := userRepository{avatarPaths: userAdapter.NewAvatarPaths(st)}
	for _, tc := range []struct{ stored, want string }{
		{
			"",
			"static/avatar.png",
		},
		{
			"portraits/u.png",
			"portraits/u.png",
		},
		{
			"https://files.example/portraits/u.png?token=old",
			"portraits/u.png",
		},
	} {
		u := repo.userFromModel(&entity.User{Avatar: tc.stored})
		require.Equal(t, tc.want, repo.avatarPaths.PublicURL(t.Context(), u.Avatar))
		require.Equal(t, tc.want, repo.toModel(t.Context(), u).Avatar)
	}
}

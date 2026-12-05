package cache

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	userAdapter "github.com/goairix/app/internal/infrastructure/adapter/user"
	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/persistence/cache/driver"
	"github.com/goairix/app/internal/infrastructure/pkg/storage"
)

func TestCachedAvatarPublicURL(t *testing.T) {
	cfg := &config.Config{}
	cfg.Storage.Driver = "local"
	cfg.Storage.CdnDomain = "https://cdn.example"
	cfg.Storage.Local.RootPath = t.TempDir()
	previous := config.Current()
	config.Publish(cfg)
	t.Cleanup(func() { config.Publish(previous) })
	st, err := storage.Init(cfg)
	require.NoError(t, err)
	paths := userAdapter.NewAvatarPaths(st)
	profiles := driver.NewMemoryCache()
	t.Cleanup(func() { require.NoError(t, profiles.Close()) })
	repo := NewCachedUserRepository(nil, paths, profiles).(*cachedUserRepository)

	for _, tc := range []struct{ cached, path string }{
		{
			"",
			"static/avatar.png",
		},
		{
			"portraits/u.png",
			"portraits/u.png",
		},
		{
			"https://cdn.example/portraits/u.png",
			"portraits/u.png",
		},
	} {
		dto := userCacheDTO{
			ID:     uuid.New(),
			Avatar: tc.cached,
		}
		key := "id:" + dto.ID.String()
		err := repo.cache.Set(
			t.Context(),
			key,
			dto,
			repo.cacheTTL,
			"user:"+dto.ID.String(),
		)
		require.NoError(t, err)
		u, err := repo.FindById(t.Context(), dto.ID)
		require.NoError(t, err)
		want := "https://cdn.example/" + tc.path
		require.Equal(t, want, paths.PublicURL(t.Context(), u.Avatar))
		require.Equal(t, want, repo.toDTO(t.Context(), u).Avatar)
		require.Equal(t, tc.path, paths.StoragePath(t.Context(), u.Avatar))
	}
}

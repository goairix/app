package cache

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/goairix/app/internal/application/passport/dto/command"
	passport "github.com/goairix/app/internal/application/passport/service"
	userService "github.com/goairix/app/internal/domain/user/service"
	userAdapter "github.com/goairix/app/internal/infrastructure/adapter/user"
	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/storage"
)

func TestLoginWithCachedAvatar(t *testing.T) {
	cfg := &config.Config{}
	cfg.Storage.Driver = "local"
	cfg.Storage.CdnDomain = "https://cdn.example"
	cfg.Storage.Local.RootPath = t.TempDir()
	cfg.Security.JWT.Secret = "test-key"
	previous := config.Current()
	config.Publish(cfg)
	t.Cleanup(func() { config.Publish(previous) })
	st, err := storage.Init(cfg)
	require.NoError(t, err)
	paths := userAdapter.NewAvatarPaths(st)
	repo := NewCachedUserRepository(nil, paths).(*cachedUserRepository)
	login := passport.NewPassportApplicationService(repo, userService.NewUserDomainService(repo), nil, paths)

	for _, tc := range []struct{ cached, path string }{
		{"", "static/avatar.png"},
		{"portraits/u.png", "portraits/u.png"},
		{"https://cdn.example/portraits/u.png", "portraits/u.png"},
	} {
		dto := userCacheDTO{ID: uuid.New(), Avatar: tc.cached}
		openID := dto.ID.String()
		key := "openid:WxMinioProgram:" + openID
		require.NoError(t, repo.cache.Set(t.Context(), key, dto, repo.cacheTTL, key))
		response, err := login.Login(t.Context(), &command.LoginCommand{UserType: "user", GrantType: "openid", OpenId: openID})
		require.NoError(t, err)
		want := "https://cdn.example/" + tc.path
		require.Equal(t, want, response.Attach.(map[string]any)["avatar"])
		u := toDomain(&dto)
		require.Equal(t, want, repo.toDTO(t.Context(), u).Avatar)
		require.Equal(t, tc.path, paths.StoragePath(t.Context(), u.Avatar))
	}
}

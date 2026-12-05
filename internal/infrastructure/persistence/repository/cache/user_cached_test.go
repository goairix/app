package cache

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	sharedVO "github.com/goairix/app/internal/domain/shared/valueobject"
	"github.com/goairix/app/internal/domain/user/model"
	"github.com/goairix/app/internal/domain/user/repository"
	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/persistence/cache/driver"
	userRepo "github.com/goairix/app/internal/infrastructure/persistence/repository/user"
)

// profileStore 在旧资料加载后、缓存回填前模拟一次状态更新。
type profileStore struct {
	repository.UserRepository
	user          model.User
	afterSnapshot func()
}

func (s *profileStore) FindById(context.Context, uuid.UUID) (*model.User, error) {
	u := s.user
	if s.afterSnapshot != nil {
		s.afterSnapshot()
		s.afterSnapshot = nil
	}
	return &u, nil
}

func (s *profileStore) ChangeStatus(_ context.Context, _ uuid.UUID, status sharedVO.BinaryStatus) error {
	s.user.Status = status
	return nil
}

func TestUserRepositoryWithoutCache(t *testing.T) {
	require.IsType(
		t,
		userRepo.NewUserRepository(nil, nil),
		NewCachedUserRepository(nil, nil, nil),
	)
}

func TestProfileLoadCannotRestoreInvalidatedStatus(t *testing.T) {
	previous := config.Current()
	config.Publish(&config.Config{})
	t.Cleanup(func() { config.Publish(previous) })
	profiles := driver.NewMemoryCache()
	t.Cleanup(func() { require.NoError(t, profiles.Close()) })
	repo := NewCachedUserRepository(nil, nil, profiles).(*cachedUserRepository)
	store := &profileStore{user: model.User{
		ID:     uuid.New(),
		Status: sharedVO.BinaryStatusTrue,
	}}
	repo.UserRepository = store
	ctx := t.Context()
	var updateErr error
	store.afterSnapshot = func() {
		updateErr = repo.ChangeStatus(ctx, store.user.ID, sharedVO.BinaryStatusFalse)
	}
	before, err := repo.FindById(ctx, store.user.ID)
	require.NoError(t, err)
	require.NoError(t, updateErr)
	require.True(t, before.Status.Bool())
	after, err := repo.FindById(ctx, store.user.ID)
	require.NoError(t, err)
	require.False(t, after.Status.Bool())
}

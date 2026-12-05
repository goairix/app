package user

import (
	"testing"

	"github.com/stretchr/testify/require"

	sharedVO "github.com/goairix/app/internal/domain/shared/valueobject"
	entity "github.com/goairix/app/internal/infrastructure/persistence/entity/user"
)

func TestUserFromModelRestoresStatus(t *testing.T) {
	repo := &userRepository{}
	for _, tc := range []struct {
		name    string
		stored  uint8
		enabled bool
	}{
		{
			"disabled",
			0,
			false,
		},
		{
			"enabled",
			1,
			true,
		},
		{
			"legacy nonzero",
			255,
			true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := repo.userFromModel(&entity.User{Status: tc.stored})
			require.Equal(t, sharedVO.BinaryStatusByBool(tc.enabled), u.Status)
		})
	}
}

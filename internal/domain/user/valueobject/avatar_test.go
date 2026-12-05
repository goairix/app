package valueobject

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAvatarReferenceWithoutStorage(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{
			"  ",
			"static/avatar.png",
		},
		{
			"  portraits/user.png ",
			"portraits/user.png",
		},
		{
			" https://cdn.example/user.png ",
			"https://cdn.example/user.png",
		},
	} {
		avatar, err := NewAvatar(tc.input)
		require.NoError(t, err)
		require.NoError(t, avatar.Validate())
		require.Equal(t, tc.want, avatar.Value())
	}
}

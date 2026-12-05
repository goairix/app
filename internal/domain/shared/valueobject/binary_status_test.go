package valueobject

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBinaryStatusEncoding(t *testing.T) {
	for _, tc := range []struct {
		raw     uint8
		enabled bool
		encoded uint8
	}{
		{
			0,
			false,
			0,
		},
		{
			1,
			true,
			1,
		},
		{
			2,
			true,
			1,
		},
		{
			255,
			true,
			1,
		},
	} {
		status := BinaryStatusByUint(tc.raw)
		require.Equal(t, tc.enabled, status.Bool())
		require.Equal(t, tc.encoded, status.Uint())
		require.Equal(t, status, BinaryStatusByBool(tc.enabled))
	}
}

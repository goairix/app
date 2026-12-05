package token

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/goairix/app/internal/infrastructure/config"
)

func TestSigningKeyRequired(t *testing.T) {
	previous := config.Current()
	t.Cleanup(func() { config.Publish(previous) })
	cfg := &config.Config{}
	cfg.Security.JWT.Secret = "unit-test-only"
	config.Publish(cfg)
	pair, err := GenerateToken("ams", map[string]any{"admin_id": 42}, nil)
	require.NoError(t, err)
	for _, unavailable := range []*config.Config{nil, {}} {
		config.Publish(unavailable)
		_, err = GenerateToken("ams", map[string]any{"admin_id": 42}, nil)
		require.Error(t, err)
		_, err = VerifyToken(pair.Token.(string))
		require.Error(t, err)
	}
}

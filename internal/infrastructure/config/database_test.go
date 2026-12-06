package config

import (
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

func TestDatabasePoolDefaultsAndExplicitZero(t *testing.T) {
	for _, tc := range []struct {
		yaml       string
		open, idle int
		lifetime   time.Duration
	}{
		{
			"database: {driver: postgres}",
			100,
			10,
			time.Hour,
		},
		{
			"database: {max_open_conns: 0, max_idle_conns: 0, conn_max_lifetime: 0s}",
			0,
			0,
			0,
		},
		{
			"database: {max_open_conns: 12, max_idle_conns: 3, conn_max_lifetime: 2m}",
			12,
			3,
			2 * time.Minute,
		},
	} {
		v := viper.New()
		v.SetConfigType("yaml")
		require.NoError(t, v.ReadConfig(strings.NewReader(tc.yaml)))
		cfg, err := decodeConfig(v)
		require.NoError(t, err)
		require.Equal(t, tc.open, cfg.Database.MaxOpenConns)
		require.Equal(t, tc.idle, cfg.Database.MaxIdleConns)
		require.Equal(t, tc.lifetime, cfg.Database.ConnMaxLifetime)
	}
}

func TestDatabaseTraceEnvironmentOverride(t *testing.T) {
	v := viper.New()
	v.Set("database.tracer_enable", false)
	t.Setenv("MAIN_DB_TRACER_ENABLE", "true")
	cfg, err := decodeConfig(v)
	require.NoError(t, err)
	require.True(t, cfg.Database.TracerEnable)
}

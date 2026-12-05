package config

import (
	"strings"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

func TestComponentConfig(t *testing.T) {
	v := viper.New()
	cfg, err := decodeConfig(v)
	require.NoError(t, err)
	require.True(t, cfg.Monitor.IsEnabled())
	require.Nil(t, cfg.Database.Enabled)
	require.Nil(t, cfg.Redis.Enabled)
	require.Nil(t, cfg.Storage.Enabled)
	v.SetConfigType("yaml")
	const settings = `database: {enabled: true}
redis: {enabled: false}
storage: {enabled: false}
monitor: {enabled: false}
message_queue: {enabled: true, driver: memory}`
	require.NoError(t, v.ReadConfig(strings.NewReader(settings)))
	t.Setenv("DATABASE_ENABLED", "false")
	t.Setenv("MQ_ENABLED", "false")
	t.Setenv("SERVER_HTTP_ENABLED", "true")
	cfg, err = decodeConfig(v)
	require.NoError(t, err)
	for _, flag := range []*bool{cfg.Database.Enabled, cfg.Redis.Enabled, cfg.Storage.Enabled} {
		require.NotNil(t, flag)
		require.False(t, *flag)
	}
	require.False(t, cfg.Monitor.IsEnabled())
	require.False(t, cfg.MessageQueue.Enabled)
	require.True(t, cfg.Server.HTTP.Enabled)
}

package di

import (
	"testing"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/stretchr/testify/require"
)

func TestComponentRequirements(t *testing.T) {
	off := false
	for _, tc := range []struct {
		name      string
		configure func(*config.Config)
		want      []string
	}{
		{"health", func(c *config.Config) { c.Server.Health.Enabled = true }, nil},
		{"login", func(c *config.Config) { c.Server.HTTP.Enabled = true }, []string{"http.passport", "database.enabled", "http.upload", "message_queue.enabled"}},
		{"file", func(c *config.Config) { c.Server.GRPC.Enabled = true }, []string{"grpc.file", "storage.enabled"}},
		{"migration", func(c *config.Config) { c.Database.Migration.Enabled = true }, []string{"database.migration.enabled", "database.enabled"}},
		{"speech", func(c *config.Config) {
			c.Database.Enabled = nil
			c.Server.WebSocket.Enabled = true
			c.ThirdParty.TTS.SpeechProvider = "aliyun"
			c.Cache.Driver = "redis"
		}, []string{"websocket.speech", "redis.enabled"}},
		{"storage redis", func(c *config.Config) {
			c.Server.GRPC.Enabled = true
			c.Database.Enabled = nil
			c.Storage.Enabled = nil
			c.Storage.Driver = "local"
			c.Storage.Local.MultipartStorage = "redis"
		}, []string{"storage.local.multipart_storage", "redis.enabled"}},
		{"event", func(c *config.Config) { c.Server.Event.Enabled = true }, []string{"event", "message_queue.enabled"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Database.Enabled = &off
			cfg.Redis.Enabled = &off
			cfg.Storage.Enabled = &off
			tc.configure(cfg)
			req, err := resolveComponents(cfg, serviceEntries(cfg))
			if tc.want == nil {
				require.NoError(t, err)
				require.Empty(t, req.resources)
				require.Empty(t, req.targets)
				return
			}
			require.Error(t, err)
			for _, s := range tc.want {
				require.ErrorContains(t, err, s)
			}
		})
	}
}

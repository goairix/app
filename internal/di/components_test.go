package di

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/goairix/app/internal/infrastructure/config"
)

func TestComponentRequirements(t *testing.T) {
	off := false
	for _, tc := range []struct {
		name      string
		configure func(*config.Config)
		want      []string
	}{
		{
			"health",
			func(c *config.Config) { c.Server.Health.Enabled = true },
			nil,
		},
		{
			"login",
			func(c *config.Config) { c.Server.HTTP.Enabled = true },
			[]string{"http.passport", "database.enabled", "http.upload", "message_queue.enabled"},
		},
		{
			"file",
			func(c *config.Config) { c.Server.GRPC.Enabled = true },
			[]string{"grpc.file", "storage.enabled"},
		},
		{
			"migration",
			func(c *config.Config) { c.Database.Migration.Enabled = true },
			[]string{"database.migration.enabled", "database.enabled"},
		},
		{
			"speech",
			func(c *config.Config) {
				c.Database.Enabled = nil
				c.Server.WebSocket.Enabled = true
				c.ThirdParty.TTS.SpeechProvider = "aliyun"
				c.Cache.Driver = "redis"
			},
			[]string{"websocket.speech", "redis.enabled"},
		},
		{
			"storage redis",
			func(c *config.Config) {
				c.Server.GRPC.Enabled = true
				c.Database.Enabled = nil
				c.Storage.Enabled = nil
				c.Storage.Driver = "local"
				c.Storage.Local.MultipartStorage = "redis"
			},
			[]string{"storage.local.multipart_storage", "redis.enabled"},
		},
		{
			"event",
			func(c *config.Config) { c.Server.Event.Enabled = true },
			[]string{"event", "message_queue.enabled"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Database.Enabled = &off
			cfg.Redis.Enabled = &off
			cfg.Storage.Enabled = &off
			tc.configure(cfg)
			req, err := resolveComponents(cfg, nil)
			if tc.want == nil {
				require.NoError(t, err)
				require.Equal(t, requirements{}, req)
				return
			}
			require.Error(t, err)
			for _, s := range tc.want {
				require.ErrorContains(t, err, s)
			}
		})
	}
}

// Component switches are independent of the inbound listeners, including for workers.
func TestStandaloneComponentSwitches(t *testing.T) {
	on := true
	cfg := &config.Config{}
	cfg.Database.Enabled = &on
	cfg.Storage.Enabled = &on
	cfg.Redis.Enabled = &on
	cfg.MessageQueue.Enabled = true
	cfg.Storage.Driver = "local"
	cfg.Storage.Local.MultipartStorage = "redis"
	req, err := resolveComponents(cfg, nil)
	require.NoError(t, err)
	require.Equal(
		t,
		requirements{
			database:   true,
			storage:    true,
			queue:      true,
			mainRedis:  true,
			cacheRedis: true,
		},
		req,
	)
}

func TestEventListenerDriver(t *testing.T) {
	cfg := &config.Config{}
	cfg.MessageQueue.Enabled = true
	for _, tc := range []struct {
		driver  string
		enabled bool
		wantErr bool
	}{
		{"", true, false},
		{"mq", true, false},
		{"other", true, true},
		{"other", false, false},
	} {
		cfg.Server.Event.Driver = tc.driver
		cfg.Server.Event.Enabled = tc.enabled
		_, err := resolveComponents(cfg, nil)
		if tc.wantErr {
			require.ErrorContains(t, err, "unsupported server.event.driver")
		} else {
			require.NoError(t, err)
		}
	}
}

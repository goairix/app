package di

import (
	"errors"
	"fmt"

	"github.com/goairix/app/internal/infrastructure/config"
)

const migrationSetting = "database.migration.enabled"

// requirements records which shared clients to open before the application starts.
type requirements struct {
	database, storage, queue bool
	mainRedis, cacheRedis    bool
	targets                  []string
}

// Explicit component settings also apply to workers without an inbound listener.
// Older configurations omit the switches and acquire only the resources needed by their services.
func resolveComponents(cfg *config.Config, targets []string) (requirements, error) {
	http, grpc := cfg.Server.HTTP.Enabled, cfg.Server.GRPC.Enabled
	ws, events := cfg.Server.WebSocket.Enabled, cfg.Server.Event.Enabled
	enabled := func(setting *bool, legacy bool) bool {
		if setting != nil {
			return *setting
		}
		return legacy
	}
	req := requirements{
		database: enabled(cfg.Database.Enabled, cfg.Database.Migration.Enabled || http || grpc || ws),
		storage:  enabled(cfg.Storage.Enabled, http || grpc),
		queue:    cfg.MessageQueue.Enabled,
		targets:  targets,
	}
	speech := ws && cfg.ThirdParty.TTS.SpeechProvider == "aliyun"
	redisAllowed := enabled(cfg.Redis.Enabled, true)
	redisMultipart := req.storage && cfg.Storage.Driver == "local" && cfg.Storage.Local.MultipartStorage == "redis"
	req.mainRedis = redisMultipart && redisAllowed
	// Explicit Redis configuration also enables profile caching and WeChat login for a SQL-backed worker.
	standaloneCache := req.database && cfg.Redis.Enabled != nil
	req.cacheRedis = redisAllowed && (standaloneCache || http || (speech && cfg.Cache.Driver == "redis"))

	var conflicts []error
	check := func(needed, available bool, caller, setting string) {
		if needed && !available {
			conflicts = append(conflicts, fmt.Errorf("%s requires %s", caller, setting))
		}
	}
	check(cfg.Database.Migration.Enabled, req.database, migrationSetting, "database.enabled")
	check(http, req.database, "http.passport", "database.enabled")
	check(http, req.storage, "http.passport", "storage.enabled")
	check(http, req.cacheRedis, "http.passport", "redis.enabled (redis.cache)")
	check(http, req.database, "http.upload", "database.enabled")
	check(http, req.storage, "http.upload", "storage.enabled")
	check(http, req.queue, "http.upload", "message_queue.enabled")
	check(grpc, req.database, "grpc.file", "database.enabled")
	check(grpc, req.storage, "grpc.file", "storage.enabled")
	check(ws, req.database, "websocket.auth", "database.enabled")
	if driver := cfg.Server.Event.Driver; events && driver != "" && driver != "mq" {
		conflicts = append(conflicts, fmt.Errorf("unsupported server.event.driver %q", driver))
	}
	check(events, req.queue, "event.file_uploaded", "message_queue.enabled")
	check(redisMultipart, redisAllowed, "storage.local.multipart_storage=redis", "redis.enabled")
	check(
		req.queue && cfg.MessageQueue.Driver == "redis",
		redisAllowed,
		"message_queue.driver=redis",
		"redis.enabled",
	)
	if speech {
		switch cfg.Cache.Driver {
		case "memory":
		case "redis":
			check(true, redisAllowed, "websocket.speech", "redis.enabled (cache.driver=redis)")
		default:
			conflicts = append(
				conflicts,
				fmt.Errorf("websocket.speech: unsupported cache.driver %q", cfg.Cache.Driver),
			)
		}
	}
	for _, name := range targets {
		if err := cfg.ValidateGRPCTarget(name); err != nil {
			conflicts = append(conflicts, err)
		}
	}
	return req, errors.Join(conflicts...)
}

// requiredComponents fails before a provider opens resources or a server publishes its endpoint.
func requiredComponents(cfg *config.Config, targets []string) requirements {
	req, err := resolveComponents(cfg, targets)
	if err != nil {
		panic(err)
	}
	return req
}

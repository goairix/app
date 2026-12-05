package di

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/goairix/app/internal/infrastructure/config"
)

// component identifies a shared resource (Redis roles use independent connections).
type component string

const (
	componentSQL         component = "database.enabled"
	componentStorage     component = "storage.enabled"
	componentMQ          component = "message_queue.enabled"
	componentMain        component = "redis.main"
	componentCache       component = "redis.cache"
	componentSpeechCache component = "cache.driver"
)

// entrySpec keeps each entry's construction next to its required resources and downstreams.
type entrySpec struct {
	name    string
	needs   []component
	targets []string
	mount   func(context.Context, *App) error
}

// serviceEntries selects business constructors from the startup snapshot, before opening any resource.
func serviceEntries(cfg *config.Config) []entrySpec {
	var entries []entrySpec
	if cfg.Database.Migration.Enabled {
		entries = append(entries, entrySpec{name: "database.migration.enabled", needs: []component{componentSQL}, mount: runMigration})
	}
	if cfg.Server.HTTP.Enabled {
		entries = append(entries,
			entrySpec{name: "http.passport", needs: []component{componentSQL, componentStorage, componentCache}, mount: mountPassport},
			entrySpec{name: "http.upload", needs: []component{componentSQL, componentStorage, componentMQ}, mount: mountUpload},
		)
		if cfg.Storage.Driver == "local" && cfg.Storage.Local.StaticEnabled {
			entries = append(entries, entrySpec{name: "http.static", needs: []component{componentStorage}, mount: mountStatic})
		}
	}
	if cfg.Server.GRPC.Enabled {
		entries = append(entries, entrySpec{name: "grpc.file", needs: []component{componentSQL, componentStorage}, mount: mountFileGRPC})
	}
	if cfg.Server.WebSocket.Enabled {
		if cfg.ThirdParty.TTS.SpeechProvider == "aliyun" {
			entries = append(entries, entrySpec{name: "websocket.speech", needs: []component{componentSpeechCache}, mount: mountSpeech})
		}
		entries = append(entries, entrySpec{name: "websocket.auth", needs: []component{componentSQL}, mount: mountWebSocket})
	}
	if cfg.Server.Event.Enabled {
		entries = append(entries, entrySpec{name: "event.file_uploaded", needs: []component{componentMQ}, mount: mountConsumer})
	}
	return entries
}

// requirements is the union of the resources and outbound connections requested by selected entries.
type requirements struct {
	resources map[component]bool
	targets   []string
}

func resolveComponents(cfg *config.Config, entries []entrySpec) (requirements, error) {
	req := requirements{resources: make(map[component]bool)}
	var conflicts []error
	allowed := func(flag *bool) bool { return flag == nil || *flag }
	for _, entry := range entries {
		for _, need := range entry.needs {
			req.resources[need] = true
			var missing string
			switch need {
			case componentSQL:
				if !allowed(cfg.Database.Enabled) {
					missing = string(need)
				}
			case componentStorage:
				if !allowed(cfg.Storage.Enabled) {
					missing = string(need)
				} else if cfg.Storage.Driver == "local" && cfg.Storage.Local.MultipartStorage == "redis" {
					req.resources[componentMain] = true
					if !allowed(cfg.Redis.Enabled) {
						missing = "redis.enabled (storage.local.multipart_storage=redis)"
					}
				}
			case componentMQ:
				if !cfg.MessageQueue.Enabled {
					missing = string(need)
				} else if cfg.MessageQueue.Driver == "redis" && !allowed(cfg.Redis.Enabled) {
					missing = "redis.enabled (message_queue.driver=redis)"
				}
			case componentSpeechCache:
				switch cfg.Cache.Driver {
				case "memory":
				case "redis":
					req.resources[componentCache] = true
					if !allowed(cfg.Redis.Enabled) {
						missing = "redis.enabled (cache.driver=redis)"
					}
				default:
					conflicts = append(conflicts, fmt.Errorf("%s: unsupported cache.driver %q", entry.name, cfg.Cache.Driver))
				}
			case componentCache, componentMain:
				if !allowed(cfg.Redis.Enabled) {
					missing = "redis.enabled (" + string(need) + ")"
				}
			default:
				conflicts = append(conflicts, fmt.Errorf("%s: unknown component %q", entry.name, need))
			}
			if missing != "" {
				conflicts = append(conflicts, fmt.Errorf("%s requires %s", entry.name, missing))
			}
		}
		for _, name := range entry.targets {
			if err := cfg.ValidateGRPCTarget(name); err != nil {
				conflicts = append(conflicts, fmt.Errorf("%s: %w", entry.name, err))
			}
			if !slices.Contains(req.targets, name) {
				req.targets = append(req.targets, name)
			}
		}
	}
	return req, errors.Join(conflicts...)
}

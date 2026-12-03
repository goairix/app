package resource

import (
	"cmp"

	"github.com/goairix/app/internal/infrastructure/config"
)

func ServiceName(cfg *config.Config) string {
	return cmp.Or(cfg.Monitor.ServiceName, cfg.App.Name)
}

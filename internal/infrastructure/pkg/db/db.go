package db

import (
	"context"

	"gorm.io/gorm"

	"github.com/goairix/app/internal/infrastructure/config"
)

// Initialize opens and checks the startup pool. The caller closes it after successful initialization.
func Initialize(ctx context.Context, cfg *config.Config) (*gorm.DB, error) {
	return initMainDB(ctx, cfg)
}

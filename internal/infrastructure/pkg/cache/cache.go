package cache

import (
	"context"
	"errors"
	"time"
)

var (
	ErrKeyExpired  = errors.New("key expired")
	ErrKeyNotExist = errors.New("key not exist")
)

// Cache stores expiring tokens in the backend selected for this service.
type Cache interface {
	Get(context.Context, string) (string, error)
	Put(context.Context, string, string, time.Duration) error
}

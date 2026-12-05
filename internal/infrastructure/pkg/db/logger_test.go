package db

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
	gormLogger "gorm.io/gorm/logger"
)

func TestTraceFormatsOnlyVisibleSQL(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	l := &GormLogger{
		LogLevel:      gormLogger.Warn,
		SlowThreshold: time.Second,
		_zapLogger:    zap.New(core),
	}
	formatted := 0
	sql := func() (string, int64) {
		formatted++
		return "SELECT 1", 1
	}
	l.Trace(t.Context(), time.Now(), sql, nil)
	l.LogLevel = gormLogger.Info
	l.Trace(t.Context(), time.Now(), sql, nil)
	require.Zero(t, formatted)
	l.Trace(t.Context(), time.Now().Add(-2*time.Second), sql, nil)
	l.Trace(t.Context(), time.Now(), sql, errors.New("query failed"))
	require.Equal(t, 2, formatted)
	require.Equal(t, "SQL SLOW: SELECT 1", logs.All()[0].Message)
	require.Equal(t, "SQL ERROR: SELECT 1", logs.All()[1].Message)
}

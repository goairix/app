package db

import (
	"context"
	"fmt"
	"runtime"
	"time"

	"github.com/pkg/errors"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	gormLogger "gorm.io/gorm/logger"

	"github.com/goairix/app/internal/infrastructure/pkg/logger"
)

const defaultSlowThresholdTime = 300 * time.Millisecond

// GormLogger gorm日志
type GormLogger struct {
	SlowThreshold time.Duration
	LogLevel      gormLogger.LogLevel
	_zapLogger    *zap.Logger
}

func NewGormLogger() gormLogger.Interface {
	return &GormLogger{
		SlowThreshold: defaultSlowThresholdTime,
		LogLevel:      gormLogger.Warn,
		_zapLogger:    logger.WithOptions(zap.WithCaller(true)),
	}
}

func (l *GormLogger) LogMode(level gormLogger.LogLevel) gormLogger.Interface {
	return &GormLogger{
		SlowThreshold: defaultSlowThresholdTime,
		LogLevel:      level,
		_zapLogger:    logger.WithOptions(zap.WithCaller(true)),
	}
}

func (l *GormLogger) Info(ctx context.Context, msg string, data ...any) {
	if l.LogLevel >= gormLogger.Info {
		var fields []logger.Field
		if len(data)%2 == 0 {
			for i, datum := range data {
				index := i + 1
				if index%2 != 0 {
					fields = append(fields, logger.Field{
						Key:   datum.(string),
						Value: data[index],
					})
				}
			}
		}
		logger.Info(ctx, msg, fields...)
	}
}

func (l *GormLogger) Warn(ctx context.Context, msg string, data ...any) {
	if l.LogLevel >= gormLogger.Warn {
		var fields []logger.Field
		if len(data)%2 == 0 {
			for i, datum := range data {
				index := i + 1
				if index%2 != 0 {
					fields = append(fields, logger.Field{
						Key:   datum.(string),
						Value: data[index],
					})
				}
			}
		}
		logger.Warn(ctx, msg, fields...)
	}
}

func (l *GormLogger) Error(ctx context.Context, msg string, data ...any) {
	if l.LogLevel >= gormLogger.Error {
		var fields []logger.Field
		if len(data)%2 == 0 {
			for i, datum := range data {
				index := i + 1
				if index%2 != 0 {
					fields = append(fields, logger.Field{
						Key:   datum.(string),
						Value: data[index],
					})
				}
			}
		}
		logger.Error(ctx, msg, fields...)
	}
}

func (l *GormLogger) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	if l.LogLevel <= gormLogger.Silent {
		return
	}
	duration := time.Since(begin).Milliseconds()
	var level zapcore.Level
	var prefix string
	switch {
	case err != nil && !errors.Is(err, gormLogger.ErrRecordNotFound):
		level, prefix = zap.ErrorLevel, "SQL ERROR: "
	case duration > l.SlowThreshold.Milliseconds():
		level, prefix = zap.WarnLevel, "SQL SLOW: "
	case l.LogLevel == gormLogger.Info:
		level, prefix = zap.DebugLevel, "SQL DEBUG: "
	default:
		return
	}
	if !l._zapLogger.Core().Enabled(level) {
		return
	}

	// GORM 展开 SQL 和调用栈都有开销，只为实际启用的日志级别计算。
	sql, rows := fc()
	_, file, line, _ := runtime.Caller(3)
	fields := []zap.Field{
		zap.String("stack_file", fmt.Sprintf("%s:%d", file, line)),
		zap.Int64("rows", rows),
		zap.String("duration", fmt.Sprintf("%dms", duration)),
	}
	if level == zap.ErrorLevel {
		fields = append(fields, zap.Error(err))
	}
	fields = append(fields, logger.TraceFields(ctx)...)
	l._zapLogger.Log(level, prefix+sql, fields...)
}

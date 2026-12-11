package logger

import (
	"context"
	"log"

	"github.com/goairix/observability/otelzap"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/goairix/app/internal/infrastructure/config"
)

type logger struct {
	raw        *zap.Logger
	caller     *zap.Logger
	exportLogs bool
}

type Field struct {
	Key   string
	Value any
}

// ErrorField 错误堆栈
func ErrorField(err error) Field {
	return Field{
		Key:   "error_field",
		Value: err,
	}
}

func AddField(key string, value any) Field {
	return Field{
		Key:   key,
		Value: value,
	}
}

func ZapLogger() *zap.Logger {
	return _logger.raw
}

var _logger *logger

// InitLogger installs the application logger and transfers ownership of its rotating file.
func InitLogger(cfg *config.Config) (func() error, error) {
	exportLogs := cfg.Monitor.IsEnabled() && cfg.Monitor.Log.OtlpEnabled
	raw, closeLog, err := newZapLogger(cfg, exportLogs)
	if err != nil {
		return nil, err
	}
	_logger = &logger{
		raw:        raw,
		caller:     raw.WithOptions(zap.AddCallerSkip(2)),
		exportLogs: exportLogs,
	}
	return closeLog, nil
}

func (l *logger) log(ctx context.Context, level zapcore.Level, message string, fields ...Field) {
	// logger 未初始化时降级到标准库日志
	if l == nil {
		if level == zapcore.FatalLevel {
			log.Fatalf("[FATAL] %s %v", message, fieldsToArgs(fields))
		}
		log.Printf(
			"[%s] %s %v",
			level.CapitalString(),
			message,
			fieldsToArgs(fields),
		)
		return
	}

	check := l.caller.Check(level, message)
	if check == nil {
		return
	}
	zapFields := make([]zap.Field, 0, len(fields)+5)
	for _, field := range fields {
		if field.Key == "error_field" {
			zapFields = append(zapFields, zap.Error(field.Value.(error)))
		} else {
			zapFields = append(zapFields, zap.Any(field.Key, field.Value))
		}
	}

	zapFields = otelzap.AppendTraceFields(ctx, zapFields, l.exportLogs)
	check.Write(zapFields...)
}

// TraceFields associates a Zap entry with the active span on both outputs.
func TraceFields(ctx context.Context) []zap.Field {
	return otelzap.AppendTraceFields(ctx, nil, _logger != nil && _logger.exportLogs)
}

// fieldsToArgs 将 Field 切片转为适合标准库日志输出的参数
func fieldsToArgs(fields []Field) []any {
	args := make([]any, 0, len(fields)*2)
	for _, f := range fields {
		args = append(args, f.Key, f.Value)
	}
	return args
}

func Debug(ctx context.Context, message string, fields ...Field) {
	_logger.log(ctx, zapcore.DebugLevel, message, fields...)
}

func Info(ctx context.Context, message string, fields ...Field) {
	_logger.log(ctx, zapcore.InfoLevel, message, fields...)
}

func Warn(ctx context.Context, message string, fields ...Field) {
	_logger.log(ctx, zapcore.WarnLevel, message, fields...)
}

func Error(ctx context.Context, message string, fields ...Field) {
	_logger.log(ctx, zapcore.ErrorLevel, message, fields...)
}

func Fatal(ctx context.Context, message string, fields ...Field) {
	_logger.log(ctx, zapcore.FatalLevel, message, fields...)
}

func Panic(ctx context.Context, message string, fields ...Field) {
	_logger.log(ctx, zapcore.PanicLevel, message, fields...)
}

func WithOptions(opts ...zap.Option) *zap.Logger {
	return _logger.raw.WithOptions(opts...)
}

package logger

import (
	"context"
	"log"

	"github.com/goairix/app/internal/infrastructure/config"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

type logger struct {
	raw        *zap.Logger
	caller     *zap.Logger
	exportLogs bool
}

type Field struct {
	Key   string
	Value interface{}
}

// ErrorField 错误堆栈
func ErrorField(err error) Field {
	return Field{Key: "error_field", Value: err}
}

func AddField(key string, value interface{}) Field {
	return Field{Key: key, Value: value}
}

func ZapLogger() *zap.Logger {
	return _logger.raw
}

var _logger *logger

// InitLogger 初始化日志
func InitLogger(cfg *config.Config) error {
	raw, err := newZapLogger(cfg)
	if err != nil {
		return err
	}
	_logger = &logger{raw: raw, caller: raw.WithOptions(zap.AddCallerSkip(2)), exportLogs: cfg.Monitor.Log.OtlpEnabled}
	return nil
}

func (l *logger) log(ctx context.Context, level zapcore.Level, message string, fields ...Field) {
	// logger 未初始化时降级到标准库日志
	if l == nil {
		if level == zapcore.FatalLevel {
			log.Fatalf("[FATAL] %s %v", message, fieldsToArgs(fields))
		}
		log.Printf("[%s] %s %v", level.CapitalString(), message, fieldsToArgs(fields))
		return
	}

	check := l.caller.Check(level, message)
	if check == nil {
		return
	}
	contextFields := TraceFields(ctx)
	zapFields := make([]zap.Field, 0, len(fields)+len(contextFields))
	for _, field := range fields {
		if field.Key == "error_field" {
			zapFields = append(zapFields, zap.Error(field.Value.(error)))
		} else {
			zapFields = append(zapFields, zap.Any(field.Key, field.Value))
		}
	}

	zapFields = append(zapFields, contextFields...)
	check.Write(zapFields...)
}

// TraceFields associates a Zap entry with the active span on both outputs.
func TraceFields(ctx context.Context) []zap.Field {
	span := trace.SpanFromContext(ctx)
	var fields []zap.Field
	if _logger != nil && _logger.exportLogs {
		// otelzap reads the context from Interface. SkipType keeps it out of the local JSON.
		fields = append(fields, zap.Field{Type: zapcore.SkipType, Interface: ctx})
	}
	if span.SpanContext().HasTraceID() {
		fields = append(fields, zap.String("trace_id", span.SpanContext().TraceID().String()))
	}
	if span.SpanContext().HasSpanID() {
		fields = append(fields, zap.String("span_id", span.SpanContext().SpanID().String()))
	}
	if spanIns, ok := span.(sdktrace.ReadWriteSpan); ok {
		fields = append(fields, zap.String("span_name", spanIns.Name()))
		if spanIns.Parent().HasSpanID() {
			fields = append(fields, zap.String("parent_span_id", spanIns.Parent().SpanID().String()))
		}
	}
	return fields
}

// fieldsToArgs 将 Field 切片转为适合标准库日志输出的参数
func fieldsToArgs(fields []Field) []interface{} {
	args := make([]interface{}, 0, len(fields)*2)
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

package logger

import (
	"context"
	"io"
	"os"
	"time"

	"github.com/goairix/app/internal/infrastructure/config"
	rotateLogs "github.com/lestrrat-go/file-rotatelogs"
	"go.opentelemetry.io/contrib/bridges/otelzap"
	"go.opentelemetry.io/otel"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

const logFileExt = ".log"

func newZapLogger(cfg *config.Config) (*zap.Logger, error) {
	zapEncoderConfig := zapcore.EncoderConfig{
		MessageKey:   "msg",                       // 结构化（json）输出：msg的key
		LevelKey:     "level",                     // 结构化（json）输出：日志级别的key（INFO，WARN，ERROR等）
		TimeKey:      "ts",                        // 结构化（json）输出：时间的key（INFO，WARN，ERROR等）
		CallerKey:    "file",                      // 结构化（json）输出：打印日志的文件对应的Key
		EncodeLevel:  zapcore.CapitalLevelEncoder, // 将日志级别转换成大写（INFO，WARN，ERROR等）
		EncodeCaller: zapcore.FullCallerEncoder,
		EncodeTime: func(t time.Time, enc zapcore.PrimitiveArrayEncoder) { // 输出的时间格式
			enc.AppendString(t.Format(time.DateTime))
		},
		EncodeDuration: func(d time.Duration, enc zapcore.PrimitiveArrayEncoder) {
			enc.AppendInt64(int64(d) / 1000000)
		},
	}

	fileWriter, err := logFileWriter(cfg.App.Name)
	if err != nil {
		return nil, err
	}

	level := zapcore.InfoLevel
	output := zapcore.AddSync(fileWriter)
	if cfg.App.Debug {
		level = zapcore.DebugLevel
		output = zapcore.NewMultiWriteSyncer(zapcore.AddSync(os.Stdout), output)
	}
	local := zapcore.NewCore(zapcore.NewJSONEncoder(zapEncoderConfig), output, level)
	if !cfg.Monitor.Log.OtlpEnabled {
		return zap.New(local, zap.AddCaller(), zap.AddStacktrace(zap.WarnLevel)), nil
	}

	provider := otel.GetLoggerProvider()
	remote := otelzap.NewCore("github.com/goairix/app", otelzap.WithLoggerProvider(provider))
	log := zap.New(zapcore.NewTee(local, remote), zap.AddCaller(), zap.AddStacktrace(zap.WarnLevel), zap.IncreaseLevel(level))
	if flusher, ok := provider.(interface{ ForceFlush(context.Context) error }); ok {
		// Fatal exits before normal shutdown, and an unrecovered panic can do the same.
		log = log.WithOptions(zap.Hooks(func(entry zapcore.Entry) error {
			if entry.Level < zapcore.PanicLevel {
				return nil
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return flusher.ForceFlush(ctx)
		}))
	}
	return log, nil
}

func logFileWriter(name string) (io.Writer, error) {
	filename := config.LogPath + "/" + name
	return rotateLogs.New(
		filename+".%Y-%m-%d"+logFileExt,
		rotateLogs.WithLinkName(filename+logFileExt),
		rotateLogs.WithMaxAge(time.Hour*24*30),    // 保存30天
		rotateLogs.WithRotationTime(time.Hour*24), // 切割频率 24小时
	)
}

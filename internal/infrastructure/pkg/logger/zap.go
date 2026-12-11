package logger

import (
	"errors"
	"io"
	"os"
	"time"

	"github.com/goairix/observability/otelzap"
	rotateLogs "github.com/lestrrat-go/file-rotatelogs"
	"go.opentelemetry.io/otel"
	otellog "go.opentelemetry.io/otel/log"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/goairix/app/internal/infrastructure/config"
)

const (
	logFileExt       = ".log"
	logBufferSize    = 256 * 1024
	logFlushInterval = time.Second
)

func newZapLogger(cfg *config.Config, exportLogs bool) (*zap.Logger, func() error, error) {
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
		return nil, nil, err
	}

	// 使用缓冲写入降低高并发下 file-rotatelogs 的全局锁竞争与双系统调用开销。
	buffered := &zapcore.BufferedWriteSyncer{
		WS:            zapcore.AddSync(fileWriter),
		Size:          logBufferSize,
		FlushInterval: logFlushInterval,
	}

	level := zapcore.InfoLevel
	var output zapcore.WriteSyncer = buffered
	if cfg.App.Debug {
		level = zapcore.DebugLevel
		output = zapcore.NewMultiWriteSyncer(zapcore.AddSync(os.Stdout), buffered)
	}
	local := zapcore.NewCore(zapcore.NewJSONEncoder(zapEncoderConfig), output, level)
	var provider otellog.LoggerProvider
	if exportLogs {
		provider = otel.GetLoggerProvider()
	}
	closeLog := func() error {
		return errors.Join(buffered.Stop(), fileWriter.Close())
	}
	return otelzap.New(
		local,
		"github.com/goairix/app",
		provider,
		zap.AddCaller(),
		zap.AddStacktrace(zap.ErrorLevel),
	), closeLog, nil
}

func logFileWriter(name string) (io.WriteCloser, error) {
	filename := config.LogPath + "/" + name
	return rotateLogs.New(
		filename+".%Y-%m-%d"+logFileExt,
		rotateLogs.WithLinkName(filename+logFileExt),
		rotateLogs.WithMaxAge(time.Hour*24*30),    // 保存30天
		rotateLogs.WithRotationTime(time.Hour*24), // 切割频率 24小时
	)
}

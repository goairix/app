package request

import (
	"context"
	"time"
)

const (
	defaultRequestTimeout = 30 * time.Second
	maxBufferSize         = 512 * 1000
	defaultMaxBodyBytes   = 16 << 20 // 16 MiB
	initScanBufferSize    = 4096
)

type requestOption struct {
	ctx            context.Context
	timeout        time.Duration
	maxBufferSize  int
	maxBodyBytes   int64
	headers        map[string]string
	tracerTransmit bool
	traceIdKey     string
	traceSpanIdKey string
}

type Option interface {
	apply(option *requestOption)
}

type optionFunc func(option *requestOption)

func (f optionFunc) apply(option *requestOption) {
	f(option)
}

// defaultRequestOptions 默认请求选项
func defaultRequestOptions() *requestOption {
	return &requestOption{
		ctx:           context.Background(),
		timeout:       defaultRequestTimeout,
		maxBufferSize: maxBufferSize,
		maxBodyBytes:  defaultMaxBodyBytes,
		headers:       make(map[string]string),
	}
}

// WithContext 设置请求上下文
func WithContext(ctx context.Context) Option {
	return optionFunc(func(option *requestOption) {
		option.ctx = ctx
	})
}

// WithTimeout 设置请求超时时间
func WithTimeout(timeout time.Duration) Option {
	return optionFunc(func(option *requestOption) {
		option.timeout = timeout
	})
}

// WithHeader 设置请求头
func WithHeader(key, value string) Option {
	return optionFunc(func(option *requestOption) {
		option.headers[key] = value
	})
}

// WithStreamMaxBufferSize 设置流式请求最大缓存大小
func WithStreamMaxBufferSize(maxBufferSize int) Option {
	return optionFunc(func(option *requestOption) {
		option.maxBufferSize = maxBufferSize
	})
}

// WithMaxBodyBytes 设置单次响应体最大读取字节数（<=0 时使用默认值）。
func WithMaxBodyBytes(maxBytes int64) Option {
	return optionFunc(func(option *requestOption) {
		if maxBytes > 0 {
			option.maxBodyBytes = maxBytes
		}
	})
}

// WithTraceContext 从context中自动提取trace信息
func WithTraceContext(ctx context.Context) Option {
	return optionFunc(func(option *requestOption) {
		option.ctx = ctx
		option.tracerTransmit = true
		option.traceIdKey = "X-Trace-Id"
		option.traceSpanIdKey = "X-Span-Id"
	})
}

// WithTracer 添加链路追踪
func WithTracer(traceIdKey, spanIdKey string) Option {
	return optionFunc(func(option *requestOption) {
		option.tracerTransmit = true
		option.traceIdKey = traceIdKey
		option.traceSpanIdKey = spanIdKey
	})
}

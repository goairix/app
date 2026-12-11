package request

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/bytedance/sonic"
	"github.com/pkg/errors"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	oteltrace "go.opentelemetry.io/otel/trace"

	"github.com/goairix/app/internal/infrastructure/pkg/logger"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/trace"
)

const maxLogErrorBodyBytes = 4096

var sharedHTTPClient = newSharedHTTPClient()

func newSharedHTTPClient() *http.Client {
	var transport *http.Transport
	if dt, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = dt.Clone()
	} else {
		transport = &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			ForceAttemptHTTP2:     true,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: time.Second,
		}
	}
	transport.MaxIdleConns = 200
	transport.MaxIdleConnsPerHost = 64
	transport.IdleConnTimeout = 90 * time.Second
	// 不设置固定 ResponseHeaderTimeout，由每次请求的 context.WithTimeout（WithTimeout）统一控制。
	return &http.Client{Transport: transport}
}

func readLimitedBody(r io.Reader, limit int64) ([]byte, error) {
	if limit <= 0 {
		limit = defaultMaxBodyBytes
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.Errorf("response body exceeds limit of %d bytes", limit)
	}
	return data, nil
}

func truncateForLog(data []byte) string {
	if len(data) <= maxLogErrorBodyBytes {
		return string(data)
	}
	return string(data[:maxLogErrorBodyBytes]) + "...(truncated)"
}

func (o *requestOption) newRequest(method, target string, body io.Reader) (*http.Request, context.CancelFunc, error) {
	ctx, cancel := context.WithTimeout(o.ctx, o.timeout)
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	for k, v := range o.headers {
		req.Header.Set(k, v)
	}
	if o.tracerTransmit {
		carrier := propagation.HeaderCarrier(req.Header)
		propagator := otel.GetTextMapPropagator()
		if len(propagator.Fields()) == 0 {
			propagation.TraceContext{}.Inject(ctx, carrier)
			propagation.Baggage{}.Inject(ctx, carrier)
		} else {
			propagator.Inject(ctx, carrier)
		}
		sc := oteltrace.SpanContextFromContext(ctx)
		if sc.IsValid() {
			req.Header.Set(o.traceIdKey, sc.TraceID().String())
			req.Header.Set(o.traceSpanIdKey, sc.SpanID().String())
		}
	}
	return req, cancel, nil
}

func request(requestUrl, method string, body io.Reader, opts ...Option) ([]byte, int, error) {
	reqOpts := defaultRequestOptions()
	for _, opt := range opts {
		opt.apply(reqOpts)
	}

	var response *http.Response
	var err error

	if reqOpts.tracerTransmit {
		var span oteltrace.Span
		reqOpts.ctx, span = trace.Tracer().Start(reqOpts.ctx, "request.HttpRequest")
		defer span.End()

		defer func() {
			if err != nil {
				span.SetStatus(codes.Error, err.Error())
				span.SetAttributes(attribute.String("request.HttpRequest.error", err.Error()))
			} else {
				span.SetStatus(codes.Ok, "")
			}
			if response != nil && response.Request != nil {
				span.SetAttributes(
					attribute.Int("http.status_code", response.StatusCode),
					attribute.String("http.method", response.Request.Method),
					attribute.String("http.url", response.Request.URL.String()),
				)
			}
		}()
	}

	req, cancel, err := reqOpts.newRequest(method, requestUrl, body)
	if err != nil {
		return nil, 0, err
	}
	defer cancel()

	response, err = sharedHTTPClient.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			err = errors.Wrap(context.DeadlineExceeded, "请求超时")
			return nil, 0, err
		}
		return nil, 0, err
	}
	defer func() {
		_ = response.Body.Close()
	}()

	b, err := readLimitedBody(response.Body, reqOpts.maxBodyBytes)
	if err == nil && response.StatusCode != 200 && response.StatusCode != 201 {
		logger.Error(
			reqOpts.ctx,
			"请求错误",
			logger.AddField("response", truncateForLog(b)),
		)
		err = errors.New("请求错误")
	}
	return b, response.StatusCode, err
}

func streamRequest(
	requestUrl string,
	method string,
	body io.Reader,
	fn func([]byte) error,
	opts ...Option,
) (int, error) {
	reqOpts := defaultRequestOptions()
	for _, opt := range opts {
		opt.apply(reqOpts)
	}

	var response *http.Response
	var err error

	if reqOpts.tracerTransmit {
		var span oteltrace.Span
		reqOpts.ctx, span = trace.Tracer().Start(reqOpts.ctx, "request.StreamRequest")
		defer span.End()

		defer func() {
			if err != nil {
				span.SetStatus(codes.Error, err.Error())
			} else {
				span.SetStatus(codes.Ok, "")
			}
			if response != nil && response.Request != nil {
				span.SetAttributes(
					attribute.Int("http.status_code", response.StatusCode),
					attribute.String("http.method", response.Request.Method),
					attribute.String("http.url", response.Request.URL.String()),
				)
			}
		}()
	}

	req, cancel, err := reqOpts.newRequest(method, requestUrl, body)
	if err != nil {
		return 0, err
	}
	defer cancel()

	response, err = sharedHTTPClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() {
		_ = response.Body.Close()
	}()

	if response.StatusCode != 200 && response.StatusCode != 201 {
		var d []byte
		d, err = readLimitedBody(response.Body, reqOpts.maxBodyBytes)
		if err == nil {
			logger.Error(
				reqOpts.ctx,
				"请求错误",
				logger.AddField("response", truncateForLog(d)),
			)
			err = errors.New(string(d))
		}
		return response.StatusCode, err
	}

	scanner := bufio.NewScanner(response.Body)
	// 从小缓冲起步按需增长至 maxBufferSize，避免高并发流式请求提前占满堆内存。
	initCap := min(initScanBufferSize, reqOpts.maxBufferSize)
	if initCap <= 0 {
		initCap = initScanBufferSize
	}
	scanBuf := make([]byte, 0, initCap)
	scanner.Buffer(scanBuf, reqOpts.maxBufferSize)
	for scanner.Scan() {
		bts := scanner.Bytes()
		if err = fn(bts); err != nil {
			logger.Error(
				reqOpts.ctx,
				"请求错误",
				logger.AddField("response", string(bts)),
			)
			return 0, err
		}
	}

	if err = scanner.Err(); err != nil {
		return response.StatusCode, err
	}

	return response.StatusCode, nil
}

// Request http请求
func Request(requestUrl, method string, body io.Reader, opts ...Option) ([]byte, int, error) {
	return request(requestUrl, method, body, opts...)
}

// StreamRequest 流式请求
func StreamRequest(
	requestUrl string,
	method string,
	body io.Reader,
	fn func([]byte) error,
	opts ...Option,
) (int, error) {
	return streamRequest(requestUrl, method, body, fn, opts...)
}

// JsonRequest json请求
func JsonRequest(requestUrl, method string, data map[string]any, opts ...Option) ([]byte, int, error) {
	dataBytes, _ := sonic.Marshal(data)
	opts = append(opts, WithHeader("Content-Type", "application/json; charset=utf-8"))
	return request(requestUrl, method, bytes.NewReader(dataBytes), opts...)
}

// FormRequest form-data请求
func FormRequest(requestUrl, method string, data map[string]string, opts ...Option) ([]byte, int, error) {
	body := url.Values{}
	for key, val := range data {
		body.Set(key, val)
	}
	reader := bytes.NewReader([]byte(body.Encode()))
	opts = append(opts, WithHeader("Content-Type", "application/x-www-form-urlencoded"))
	return request(requestUrl, method, reader, opts...)
}

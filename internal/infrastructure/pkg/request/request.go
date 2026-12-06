package request

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"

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

	client := &http.Client{}
	response, err = client.Do(req)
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

	b, err := io.ReadAll(response.Body)
	if err == nil && response.StatusCode != 200 && response.StatusCode != 201 {
		logger.Error(
			reqOpts.ctx,
			"请求错误",
			logger.AddField("response", string(b)),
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

	client := &http.Client{}
	response, err = client.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() {
		_ = response.Body.Close()
	}()

	if response.StatusCode != 200 && response.StatusCode != 201 {
		var d []byte
		d, err = io.ReadAll(response.Body)
		if err == nil {
			logger.Error(
				reqOpts.ctx,
				"请求错误",
				logger.AddField("response", string(d)),
			)
			err = errors.New(string(d))
		}
		return response.StatusCode, err
	}

	scanner := bufio.NewScanner(response.Body)
	// increase the buffer size to avoid running out of space
	scanBuf := make([]byte, 0, reqOpts.maxBufferSize)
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

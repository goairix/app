package sse

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bytedance/sonic"
)

const (
	defaultMaxLineBytes      = 1 << 20  // 1 MiB 单行上限
	defaultMaxEventBytes     = 4 << 20  // 4 MiB 单事件累计上限
	defaultMaxErrorBodyBytes = 64 << 10 // 64 KiB 400 错误体上限
)

var sharedSSEHTTPClient = newSharedSSEHTTPClient()

func newSharedSSEHTTPClient() *http.Client {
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
	transport.ResponseHeaderTimeout = 30 * time.Second
	return &http.Client{Transport: transport}
}

// Event 表示一个解析后的SSE事件
// 兼容：标准SSE与payload内含event的风格
type Event struct {
	ID    string          // 来自 id: 行
	Event string          // 来自 event: 行；若缺失则默认为 "message"；若payload含 event 字段则覆盖
	Data  json.RawMessage // 来自 data: 多行拼接后的完整JSON字符串
	Retry int             // 来自 retry: 行（毫秒）
}

// connectOption 连接选项
// Method 默认为 GET；如需POST流式可设置 Body 与 Headers
type connectOption struct {
	Method  string
	Headers map[string]string
	Body    io.Reader
}

type ConnectOption func(*connectOption)

func WithMethod(method string) ConnectOption {
	return func(o *connectOption) {
		o.Method = method
	}
}

func WithHeaders(headers map[string]string) ConnectOption {
	return func(o *connectOption) {
		o.Headers = headers
	}
}

func WithBody(body io.Reader) ConnectOption {
	return func(o *connectOption) {
		o.Body = body
	}
}

// Client SSE 客户端
type Client struct {
	httpClient *http.Client
}

func NewSSEClient() *Client {
	return &Client{httpClient: sharedSSEHTTPClient}
}

type eventNameProbe struct {
	Event string `json:"event"`
}

// resolveEventName 保留旧接口约定，JSON 正文中有效的 event 字段优先。
func resolveEventName(name, payload string) string {
	trimmed := strings.TrimSpace(payload)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		var probe eventNameProbe
		if sonic.UnmarshalString(trimmed, &probe) == nil && probe.Event != "" {
			return probe.Event
		}
	}
	if name == "" {
		return "message"
	}
	return name
}

// readBoundedLine 按最大字节上限读取一行，防止无换行的畸形流无限撑爆内存。
func readBoundedLine(reader *bufio.Reader, maxBytes int) (string, error) {
	var buf []byte
	for {
		fragment, isPrefix, err := reader.ReadLine()
		if err != nil {
			if len(buf) > 0 && errors.Is(err, io.EOF) {
				return string(buf), nil
			}
			return "", err
		}
		if len(buf)+len(fragment) > maxBytes {
			return "", errors.New("sse line exceeds maximum size")
		}
		if !isPrefix && len(buf) == 0 {
			return string(fragment), nil
		}
		buf = append(buf, fragment...)
		if !isPrefix {
			return string(buf), nil
		}
	}
}

// Connect 建立SSE连接并解析事件
// 返回：事件通道、错误通道、取消函数
func (c *Client) Connect(
	ctx context.Context,
	url string,
	opts ...ConnectOption,
) (<-chan Event, <-chan error, func(), error) {
	opt := &connectOption{
		Method: http.MethodGet,
	}
	for _, o := range opts {
		o(opt)
	}

	req, err := http.NewRequest(opt.Method, url, opt.Body)
	if err != nil {
		return nil, nil, nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	req = req.WithContext(ctx)

	// 必要请求头
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Cache-Control", "no-cache")
	for k, v := range opt.Headers {
		req.Header.Set(k, v)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		cancel()
		return nil, nil, nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer cancel()
		defer func() {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
		}()

		if resp.StatusCode == http.StatusBadRequest {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, defaultMaxErrorBodyBytes))
			return nil, nil, nil, errors.New(string(b))
		}
		return nil, nil, nil, errors.New("unexpected status: " + resp.Status)
	}

	evCh := make(chan Event, 128)
	errCh := make(chan error, 1)

	go func() {
		defer cancel()
		defer close(evCh)
		defer close(errCh)
		defer func() {
			_ = resp.Body.Close()
		}()

		reader := bufio.NewReader(resp.Body)
		var (
			dataLines     []string
			dataByteCount int
			eventName     string
			id            string
			retry         int
		)

		commit := func() bool {
			if len(dataLines) == 0 && eventName == "" && id == "" && retry == 0 { // 空消息忽略
				return true
			}
			payload := strings.Join(dataLines, "\n")
			// 消费者可能已停止读通道，取消必须同时唤醒网络读取与事件投递。
			select {
			case evCh <- Event{
				ID:    id,
				Event: resolveEventName(eventName, payload),
				Data:  json.RawMessage(payload),
				Retry: retry,
			}:
			case <-ctx.Done():
				return false
			}
			// 重置状态
			clear(dataLines)
			dataLines = dataLines[:0]
			dataByteCount = 0
			eventName = ""
			id = ""
			retry = 0
			return true
		}

		for {
			var line string
			line, err = readBoundedLine(reader, defaultMaxLineBytes)
			if err != nil {
				if !errors.Is(err, io.EOF) {
					errCh <- err
				}
				return
			}

			if line == "" { // 消息边界
				if !commit() {
					return
				}
				continue
			}
			if strings.HasPrefix(line, ":") {
				// 注释心跳，忽略
				continue
			}
			// 解析字段名与值
			colon := strings.IndexByte(line, ':')
			if colon < 0 {
				continue
			}
			field := line[:colon]
			value := strings.TrimSpace(line[colon+1:])

			switch field {
			case "data":
				dataByteCount += len(value) + 1
				if dataByteCount > defaultMaxEventBytes {
					errCh <- errors.New("sse event payload exceeds maximum size")
					return
				}
				dataLines = append(dataLines, value)
			case "event":
				eventName = value
			case "id":
				id = value
			case "retry":
				if n, _ := strconv.Atoi(value); n > 0 {
					retry = n
				}
			default:
				// 其他字段忽略
			}
		}
	}()

	return evCh, errCh, cancel, nil
}

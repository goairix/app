package sse

import (
	"bytes"
	"fmt"
	"html"
	"net/http"
	"strings"
	"sync"

	"github.com/bytedance/sonic"
	"github.com/pkg/errors"

	"github.com/goairix/app/internal/infrastructure/pkg/helper"
)

// Writer 用于向客户端发送 Server-Sent Events（SSE）数据流。
// 封装了 http.ResponseWriter 与 http.Flusher，提供线程安全、带缓冲刷新、
// 符合 W3C SSE 规范的事件写入能力。
type Writer struct {
	mu      sync.Mutex
	writer  http.ResponseWriter
	flusher http.Flusher
}

// NewSSEWriter 创建并初始化一个 SSE Writer 实例。
func NewSSEWriter(w http.ResponseWriter) (*Writer, error) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return nil, errors.New("http.ResponseWriter flusher not supported")
	}

	// SSE响应头
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	return &Writer{
		writer:  w,
		flusher: flusher,
	}, nil
}

func (w *Writer) writeLocked(data []byte) (int, error) {
	return w.writer.Write(data)
}

func writeDataBytes(builder *strings.Builder, data []byte) {
	if bytes.IndexByte(data, '\n') < 0 {
		builder.WriteString("data: ")
		builder.Write(data)
		builder.WriteByte('\n')
		return
	}
	for len(data) > 0 {
		idx := bytes.IndexByte(data, '\n')
		builder.WriteString("data: ")
		if idx < 0 {
			builder.Write(data)
			builder.WriteByte('\n')
			return
		}
		builder.Write(data[:idx])
		builder.WriteByte('\n')
		data = data[idx+1:]
		if len(data) == 0 {
			builder.WriteString("data: \n")
			return
		}
	}
}

// Flush 刷新缓冲区，将所有待发送数据立即推送到客户端。
func (w *Writer) Flush() {
	w.mu.Lock()
	w.flusher.Flush()
	w.mu.Unlock()
}

// WriteEvent 写入标准SSE事件
func (w *Writer) WriteEvent(event string, payload any, id string) error {
	data, err := sonic.Marshal(payload)
	if err != nil {
		return err
	}
	escapedEvent := escapeSSEFieldValue(event)
	escapedID := ""
	if id != "" {
		escapedID = escapeSSEFieldValue(id)
	}

	var builder strings.Builder
	builder.Grow(len(data) + len(escapedEvent) + len(escapedID) + 32)
	if escapedID != "" {
		builder.WriteString("id: ")
		builder.WriteString(escapedID)
		builder.WriteByte('\n')
	}
	builder.WriteString("event: ")
	builder.WriteString(escapedEvent)
	builder.WriteByte('\n')
	writeDataBytes(&builder, data)
	builder.WriteByte('\n')

	w.mu.Lock()
	_, err = w.writeLocked(helper.StringToBytes(builder.String()))
	w.mu.Unlock()
	return err
}

// WriteData 仅写入data
func (w *Writer) WriteData(payload any) error {
	data, err := sonic.Marshal(payload)
	if err != nil {
		return err
	}

	var builder strings.Builder
	builder.Grow(len(data) + 16)
	builder.WriteString("data: ")
	builder.Write(data)
	builder.WriteString("\n\n")

	w.mu.Lock()
	_, err = w.writeLocked(helper.StringToBytes(builder.String()))
	w.mu.Unlock()
	return err
}

// WriteDataWithID 仅写入data且可选id
func (w *Writer) WriteDataWithID(payload any, id string) error {
	data, err := sonic.Marshal(payload)
	if err != nil {
		return err
	}
	escapedID := ""
	if id != "" {
		escapedID = escapeSSEFieldValue(id)
	}

	var builder strings.Builder
	builder.Grow(len(data) + len(escapedID) + 24)
	if escapedID != "" {
		builder.WriteString("id: ")
		builder.WriteString(escapedID)
		builder.WriteByte('\n')
	}
	writeDataBytes(&builder, data)
	builder.WriteByte('\n')

	w.mu.Lock()
	_, err = w.writeLocked(helper.StringToBytes(builder.String()))
	w.mu.Unlock()
	return err
}

// WriteComment 注释心跳或备注（SSE注释行），每条消息以空行结束
func (w *Writer) WriteComment(comment string) error {
	escaped := escapeSSEFieldValue(comment)
	var builder strings.Builder
	builder.Grow(len(escaped) + 4)
	builder.WriteString(": ")
	builder.WriteString(escaped)
	builder.WriteString("\n\n")

	w.mu.Lock()
	_, err := w.writeLocked(helper.StringToBytes(builder.String()))
	w.mu.Unlock()
	return err
}

// WriteRetry 设置浏览器自动重连的间隔（毫秒）
func (w *Writer) WriteRetry(ms int) error {
	w.mu.Lock()
	_, err := fmt.Fprintf(w.writer, "retry: %d\n\n", ms)
	w.mu.Unlock()
	return err
}

// WriteID 仅写入id一条消息（用于同步Last-Event-ID游标）
func (w *Writer) WriteID(id string) error {
	escaped := escapeSSEFieldValue(id)
	w.mu.Lock()
	_, err := fmt.Fprintf(w.writer, "id: %s\n\n", escaped)
	w.mu.Unlock()
	return err
}

// WriteDataLines 写入多行data（当JSON包含换行时更规范）
func (w *Writer) WriteDataLines(payload any) error {
	data, err := sonic.Marshal(payload)
	if err != nil {
		return err
	}
	var builder strings.Builder
	builder.Grow(len(data) + 16)
	writeDataBytes(&builder, data)
	builder.WriteByte('\n')

	w.mu.Lock()
	_, err = w.writeLocked(helper.StringToBytes(builder.String()))
	w.mu.Unlock()
	return err
}

func (w *Writer) WriteEventAndFlush(event string, payload any, id string) error {
	if err := w.WriteEvent(event, payload, id); err != nil {
		return err
	}
	w.Flush()
	return nil
}

func (w *Writer) WriteDataAndFlush(payload any) error {
	if err := w.WriteData(payload); err != nil {
		return err
	}
	w.Flush()
	return nil
}

func (w *Writer) WriteDataWithIDAndFlush(payload any, id string) error {
	if err := w.WriteDataWithID(payload, id); err != nil {
		return err
	}
	w.Flush()
	return nil
}

func (w *Writer) WriteCommentAndFlush(comment string) error {
	if err := w.WriteComment(comment); err != nil {
		return err
	}
	w.Flush()
	return nil
}

func (w *Writer) WriteRetryAndFlush(ms int) error {
	if err := w.WriteRetry(ms); err != nil {
		return err
	}
	w.Flush()
	return nil
}

func (w *Writer) WriteIDAndFlush(id string) error {
	if err := w.WriteID(id); err != nil {
		return err
	}
	w.Flush()
	return nil
}

func (w *Writer) WriteDataLinesAndFlush(payload any) error {
	if err := w.WriteDataLines(payload); err != nil {
		return err
	}
	w.Flush()
	return nil
}

var sseFieldReplacer = strings.NewReplacer("\n", " ", "\r", " ")

// escapeSSEFieldValue 转义 SSE 字段值中的特殊字符，防止破坏 SSE 格式和 XSS 攻击
func escapeSSEFieldValue(value string) string {
	return html.EscapeString(sseFieldReplacer.Replace(value))
}

package speech

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"syscall"

	"github.com/gorilla/websocket"

	"github.com/goairix/app/internal/infrastructure/pkg/third_party/tts/driver"
	"github.com/goairix/app/internal/infrastructure/pkg/websocket/message"
)

// session owns exactly one stream. Its result listener stops the stream and then
// closes done, including on disconnect and on a terminal recognition result.
type session struct {
	converter driver.SpeechTextConverter
	cancel    context.CancelFunc
	done      chan struct{}
}

// Manager holds only the sessions of its listener. Messages for each client
// arrive serially from its reader, while recognition results arrive concurrently.
type Manager struct {
	mu       sync.Mutex
	sessions map[string]*session
	create   func(context.Context) (driver.SpeechTextConverter, error)
	format   string
	send     func(string, message.Type, string) error
}

// NewManager binds the stream factory and output to this listener's resources.
func NewManager(
	format string,
	create func(context.Context) (driver.SpeechTextConverter, error),
	send func(string, message.Type, string) error,
) *Manager {
	return &Manager{
		sessions: make(map[string]*session),
		format:   format,
		create:   create,
		send:     send,
	}
}

func (m *Manager) lookup(id string) *session {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[id]
}

// Disconnect blocks until the result listener has released this client's stream.
func (m *Manager) Disconnect(id string) {
	if s := m.lookup(id); s != nil {
		s.cancel()
		<-s.done
	}
}

// SendAudioData forwards one binary frame to the current stream.
func (m *Manager) SendAudioData(ctx context.Context, id string, data []byte) error {
	s := m.lookup(id)
	if s == nil {
		return errors.New("语音识别会话不存在")
	}
	err := s.converter.SendAudioStream(ctx, data)
	if isFatalAudioConnError(err) {
		// 上游连接已意外断开且 SDK 可能不会回调 onClose，主动取消避免僵尸会话与协程泄漏。
		s.cancel()
	}
	return err
}

func isFatalAudioConnError(err error) bool {
	return errors.Is(err, net.ErrClosed) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, websocket.ErrCloseSent)
}

package speech

import (
	"context"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/goairix/app/internal/infrastructure/pkg/third_party/tts/driver"
	"github.com/goairix/app/internal/infrastructure/pkg/websocket/message"
)

// blockingStream holds the provider's shutdown acknowledgement until released.
type blockingStream struct {
	driver.SpeechTextConverter
	closing chan struct{}
	release chan struct{}
	stops   atomic.Int64
}

func (s *blockingStream) StartStreamRecognition(
	context.Context,
	driver.SpeechRecognitionConfig,
) (chan *driver.Text, chan error, error) {
	return make(chan *driver.Text), make(chan error), nil
}

func (s *blockingStream) GetInitCompleteChan() chan struct{} {
	ready := make(chan struct{})
	close(ready)
	return ready
}

func (s *blockingStream) StopStreamRecognition(context.Context) error {
	if s.stops.Add(1) == 1 {
		close(s.closing)
	}
	<-s.release
	return nil
}

func TestDisconnectJoinsResultListenerAndReleasesSessionOnce(t *testing.T) {
	stream := &blockingStream{
		closing: make(chan struct{}),
		release: make(chan struct{}),
	}
	var starts int
	m := NewManager(
		"pcm",
		func(context.Context) (driver.SpeechTextConverter, error) {
			starts++
			return stream, nil
		},
		func(string, message.Type, string) error {
			return nil
		},
	)
	ctx, cancel := context.WithCancel(t.Context())
	for range 2 {
		if err := m.HandleSpeechMessage(ctx, "client", []byte(`{"action":"start"}`)); err != nil {
			t.Fatal(err)
		}
	}
	if starts != 1 {
		t.Fatalf("repeated start created %d streams", starts)
	}
	cancel()
	select {
	case <-stream.closing:
	case <-time.After(time.Second):
		t.Fatal("recognition result listener did not react to cancellation")
	}
	done := make(chan struct{})
	go func() {
		m.Disconnect("client")
		close(done)
	}()
	if m.lookup("client") == nil {
		t.Fatal("session removed while its stream was closing")
	}
	close(stream.release)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("disconnect never returned")
	}
	m.Disconnect("client")
	if m.lookup("client") != nil || stream.stops.Load() != 1 {
		t.Fatalf(
			"sessions=%d, stream stops=%d",
			len(m.sessions),
			stream.stops.Load(),
		)
	}
}

func TestListenDrainsBufferedResultAfterFailuresClosed(t *testing.T) {
	var mu sync.Mutex
	var sent []string
	m := NewManager("pcm", nil, func(_ string, _ message.Type, data string) error {
		mu.Lock()
		sent = append(sent, data)
		mu.Unlock()
		return nil
	})

	for range 50 {
		results := make(chan *driver.Text, 1)
		failures := make(chan error)
		results <- &driver.Text{Content: "final-text", IsEnd: true}
		close(results)
		close(failures)

		mu.Lock()
		sent = nil
		mu.Unlock()
		m.listen(t.Context(), "client", results, failures)
		mu.Lock()
		got := append([]string(nil), sent...)
		mu.Unlock()
		require.Len(t, got, 1)
		require.Contains(t, got[0], "final-text")
	}
}

type failingAudioStream struct {
	driver.SpeechTextConverter
	sendErr error
	stops   atomic.Int64
}

func (s *failingAudioStream) StartStreamRecognition(
	context.Context,
	driver.SpeechRecognitionConfig,
) (chan *driver.Text, chan error, error) {
	return make(chan *driver.Text), make(chan error), nil
}

func (s *failingAudioStream) GetInitCompleteChan() chan struct{} {
	ready := make(chan struct{})
	close(ready)
	return ready
}

func (s *failingAudioStream) SendAudioStream(context.Context, []byte) error {
	return s.sendErr
}

func (s *failingAudioStream) StopStreamRecognition(context.Context) error {
	s.stops.Add(1)
	return nil
}

func TestSendAudioDataTearsDownSessionOnEPIPE(t *testing.T) {
	stream := &failingAudioStream{sendErr: syscall.EPIPE}
	m := NewManager(
		"pcm",
		func(context.Context) (driver.SpeechTextConverter, error) { return stream, nil },
		func(string, message.Type, string) error { return nil },
	)

	require.NoError(t, m.HandleSpeechMessage(t.Context(), "client", []byte(`{"action":"start"}`)))
	require.ErrorIs(t, m.SendAudioData(t.Context(), "client", []byte("pcm")), syscall.EPIPE)
	require.Eventually(t, func() bool {
		return m.lookup("client") == nil && stream.stops.Load() == 1
	}, time.Second, 5*time.Millisecond)
}

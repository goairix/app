package speech

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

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

package aliyun

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

// stalledRecognition emulates the SDK's synchronous writes. Closing its underlying
// socket is the only way to unblock the writer when the peer stops reading.
type stalledRecognition struct {
	sending  chan struct{}
	stopping chan struct{}
	closed   chan struct{}
	closes   atomic.Int64
}

func (r *stalledRecognition) SendAudioData([]byte) error {
	close(r.sending)
	<-r.closed
	return net.ErrClosed
}

func (r *stalledRecognition) Stop() (chan bool, error) {
	close(r.stopping)
	<-r.closed
	return nil, net.ErrClosed
}

func (r *stalledRecognition) Shutdown() {
	if r.closes.Add(1) == 1 {
		close(r.closed)
	}
}

func TestStopInterruptsStalledProviderWrite(t *testing.T) {
	for _, audio := range []bool{false, true} {
		name := "stop frame"
		if audio {
			name = "audio frame"
		}
		t.Run(name, func(t *testing.T) {
			r := &stalledRecognition{
				sending:  make(chan struct{}),
				stopping: make(chan struct{}),
				closed:   make(chan struct{}),
			}
			s := new(Speech)
			s.active.Store(&recognitionStream{recognition: r})
			sent := make(chan error, 1)
			if audio {
				go func() { sent <- s.SendAudioStream(context.Background(), []byte("audio")) }()
				select {
				case <-r.sending:
				case <-time.After(time.Second):
					t.Fatal("audio write did not start")
				}
			}
			stopped := make(chan error, 1)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			go func() { stopped <- s.StopStreamRecognition(ctx) }()
			select {
			case <-r.closed:
			case <-ctx.Done():
				t.Fatal("blocked recognizer still open")
			}
			if err := <-stopped; !errors.Is(err, net.ErrClosed) {
				t.Fatalf("stop=%v", err)
			}
			if audio {
				if err := <-sent; !errors.Is(err, net.ErrClosed) {
					t.Fatalf("send=%v", err)
				}
			}
			if err := s.StopStreamRecognition(t.Context()); err != nil || r.closes.Load() != 1 {
				t.Fatalf("second stop=%v, socket shutdowns=%d", err, r.closes.Load())
			}
		})
	}
}

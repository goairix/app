package aliyun

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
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

func TestConvertSpeechToTextReceivesFinalResult(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))

		var startMsg struct {
			Header struct {
				Name   string `json:"name"`
				TaskID string `json:"task_id"`
			} `json:"header"`
		}
		if err = conn.ReadJSON(&startMsg); err != nil {
			t.Error(err)
			return
		}
		if err = conn.WriteMessage(
			websocket.TextMessage,
			[]byte(`{"header":{"namespace":"SpeechRecognizer","name":"RecognitionStarted","status":20000000,"task_id":"`+startMsg.Header.TaskID+`"}}`),
		); err != nil {
			t.Error(err)
			return
		}

		for {
			typ, data, readErr := conn.ReadMessage()
			if readErr != nil {
				return
			}
			if typ == websocket.TextMessage && strings.Contains(string(data), "StopRecognition") {
				_ = conn.WriteMessage(
					websocket.TextMessage,
					[]byte(`{"header":{"namespace":"SpeechRecognizer","name":"RecognitionCompleted","status":20000000,"task_id":"`+startMsg.Header.TaskID+`"},"payload":{"result":"你好世界"}}`),
				)
				return
			}
		}
	}))
	defer srv.Close()

	s := &Speech{
		url:             "ws" + strings.TrimPrefix(srv.URL, "http"),
		format:          "pcm",
		appKey:          "test-app",
		connectionToken: "test-token",
	}

	got, err := s.ConvertSpeechToText(t.Context(), bytes.NewReader(bytes.Repeat([]byte{1, 2}, 100)))
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "你好世界", got.Content)
	require.True(t, got.IsEnd)
}

func TestIsTerminalConnError(t *testing.T) {
	for _, err := range []error{
		net.ErrClosed,
		syscall.EPIPE,
		syscall.ECONNRESET,
		io.EOF,
		websocket.ErrCloseSent,
	} {
		require.True(t, isTerminalConnError(err))
	}
	require.False(t, isTerminalConnError(errors.New("temporary write error")))
}

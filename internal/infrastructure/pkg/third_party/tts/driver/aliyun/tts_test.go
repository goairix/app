package aliyun

import (
	"bytes"
	"context"
	"io"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

type guardedWriter struct {
	closed atomic.Bool
	mu     sync.Mutex
	buf    bytes.Buffer
	raced  atomic.Bool
}

func (w *guardedWriter) Write(p []byte) (int, error) {
	if w.closed.Load() {
		w.raced.Store(true)
		return 0, io.ErrClosedPipe
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func TestWaitContextPrefersCompletionOverClose(t *testing.T) {
	p := &userParam{TaskID: "t1"}
	tts := &TTS{param: p}

	// 反复运行验证当 ch 与 closedCh 同时就绪时，优先返回成功而非随机误报提前断开。
	for range 100 {
		p.reset(nil, maxTTSAudioBytes)
		tts.onSynthesisResult([]byte("audio-bytes"), p)

		ch := make(chan bool, 1)
		ch <- true
		close(ch)
		tts.onClose(p)

		var got []byte
		var failed error
		tts.WaitContext(
			t.Context(),
			ch,
			func(r io.Reader) {
				var err error
				got, err = io.ReadAll(r)
				require.NoError(t, err)
			},
			func(err error) { failed = err },
		)
		require.NoError(t, failed)
		require.Equal(t, []byte("audio-bytes"), got)
	}
}

func TestWaitContextDetachesWriterAndSafeOnReuse(t *testing.T) {
	p := &userParam{TaskID: "t2"}
	tts := &TTS{param: p}

	for range 20 {
		w := &guardedWriter{}
		p.reset(w, 0)

		ctx, cancel := context.WithCancel(t.Context())
		ch := make(chan bool)

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			for range 50 {
				tts.onSynthesisResult([]byte("chunk"), p)
			}
		}()
		go func() {
			defer wg.Done()
			tts.onClose(p)
		}()

		cancel()
		var failed error
		tts.WaitContext(ctx, ch, func(io.Reader) {}, func(err error) { failed = err })
		// WaitContext 返回后标记 writer 已关闭，后续任何延迟回调都不应再写入调用方 writer。
		w.closed.Store(true)
		wg.Wait()

		require.Error(t, failed)
		require.False(t, w.raced.Load(), "callback wrote to caller writer after WaitContext returned")
	}
}

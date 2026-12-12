package aliyun

import (
	"bytes"
	"context"
	"io"
	"log"
	"os"
	"sync"
	"time"

	nls "github.com/aliyun/alibabacloud-nls-go-sdk"
	"github.com/goairix/fs/v2"
	"github.com/pkg/errors"

	"github.com/goairix/app/internal/infrastructure/pkg/storage"
	"github.com/goairix/app/internal/infrastructure/pkg/third_party/tts/driver"
	"github.com/goairix/app/internal/infrastructure/pkg/third_party/tts/driver/helper"
)

const (
	maxTTSAudioBytes  = 32 << 20 // 32 MiB 单次语音合成内存上限
	defaultTTSWaitTTL = 60 * time.Second
)

// TTS 文字转语音
type TTS struct {
	speechSynthesis *nls.SpeechSynthesis
	Reader          io.Reader
	config          driver.TTSConfig
	storage         *storage.Storage
	callMu          sync.Mutex // 串行化同一实例上的合成调用，避免共享缓冲区/流互相覆盖
	param           *userParam
}

type userParam struct {
	mu       sync.Mutex
	active   bool
	Writer   io.Writer
	buf      *bytes.Buffer
	written  int
	maxBytes int
	writeErr error
	closed   chan struct{}
	Logger   *nls.NlsLogger
	TaskID   string
}

func (p *userParam) reset(target io.Writer, maxBytes int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.active = true
	if target == nil {
		p.buf = bytes.NewBuffer(nil)
		p.Writer = p.buf
	} else {
		p.buf = nil
		p.Writer = target
	}
	p.written = 0
	p.maxBytes = maxBytes
	p.writeErr = nil
	p.closed = make(chan struct{})
}

// detach 在 WaitContext 返回前清空写入目标并标记非活跃，避免延迟回调继续写入调用方缓冲或 writer。
func (p *userParam) detach() (data []byte, writeErr error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.active = false
	p.Writer = nil
	writeErr = p.writeErr
	if p.buf != nil {
		data = bytes.Clone(p.buf.Bytes())
	}
	return data, writeErr
}

func (p *userParam) markClosed() {
	p.mu.Lock()
	if p.active && p.closed != nil {
		close(p.closed)
		p.closed = nil
	}
	p.mu.Unlock()
}

func (p *userParam) closedChan() <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

func (service *Service) NewTTS(ctx context.Context, cfg driver.TTSConfig, fs *storage.Storage) (*TTS, error) {
	if cfg.TaskID == "" {
		return nil, errors.New("缺少TaskID")
	}

	token, err := service.GetToken(ctx)
	if err != nil {
		return nil, err
	}

	current := service.Config
	ttsConfig := nls.NewConnectionConfigWithToken(
		nls.DEFAULT_URL,
		current.ThirdParty.TTS.Provider.Aliyun.AppKey,
		token.Token.Id,
	)

	nlsLogger := nls.NewNlsLogger(os.Stderr, "TaskID-"+cfg.TaskID+": ", log.LstdFlags|log.Lmicroseconds)
	nlsLogger.SetLogSil(false)
	if current.App.Debug {
		nlsLogger.SetDebug(true)
	}

	ttsUserParam := &userParam{
		TaskID: cfg.TaskID,
		Logger: nlsLogger,
	}
	ttsUserParam.reset(nil, maxTTSAudioBytes)

	tts := &TTS{
		config:  cfg,
		storage: fs,
		Reader:  ttsUserParam.buf,
		param:   ttsUserParam,
	}

	speechSynthesis, err := nls.NewSpeechSynthesis(
		ttsConfig,
		nlsLogger,
		false,
		tts.onTaskFailed,
		tts.onSynthesisResult,
		nil,
		tts.onCompleted,
		tts.onClose,
		ttsUserParam,
	)
	if err != nil {
		return nil, err
	}

	tts.speechSynthesis = speechSynthesis

	return tts, nil
}

// Start 开始任务
func (tts *TTS) Start(text string) (chan bool, error) {
	return tts.startWithVoiceFormat(text, tts.config.Voice, tts.config.Format)
}

func (tts *TTS) startWithVoiceFormat(text, voice, format string) (chan bool, error) {
	if text == "" {
		return nil, errors.New("文本为空")
	}
	param := nls.DefaultSpeechSynthesisParam()
	if voice != "" {
		param.Voice = voice
	}
	if format != "" {
		param.Format = format
	}

	ch, err := tts.speechSynthesis.Start(text, param, nil)
	if err != nil {
		return nil, err
	}

	return ch, nil
}

// Wait 等待任务完成
func (tts *TTS) Wait(ch chan bool, onCompleted func(reader io.Reader), onFailed func(err error)) {
	tts.WaitContext(context.Background(), ch, onCompleted, onFailed)
}

// WaitContext 等待任务完成，同时监听 ctx 取消、连接提前断开与超时。
func (tts *TTS) WaitContext(
	ctx context.Context,
	ch chan bool,
	onCompleted func(reader io.Reader),
	onFailed func(err error),
) {
	timer := time.NewTimer(defaultTTSWaitTTL)
	defer timer.Stop()

	var closedCh <-chan struct{}
	if tts.param != nil {
		closedCh = tts.param.closedChan()
	}

	shutdownAndDetach := func() ([]byte, error) {
		if tts.speechSynthesis != nil {
			tts.speechSynthesis.Shutdown()
		}
		if tts.param != nil {
			return tts.param.detach()
		}
		return nil, nil
	}

	finishResult := func(done, ok bool) {
		data, writeErr := shutdownAndDetach()
		if !ok || !done {
			onFailed(errors.New("Wait Failed"))
			return
		}
		if writeErr != nil {
			onFailed(writeErr)
			return
		}
		if tts.param != nil {
			onCompleted(bytes.NewReader(data))
			return
		}
		onCompleted(tts.Reader)
	}

	select {
	case done, ok := <-ch:
		finishResult(done, ok)
	case <-closedCh:
		// 正常结束时 SDK 会先写 ch 再触发 onClose；两者同时就绪时优先消费 ch，避免误报提前断开。
		select {
		case done, ok := <-ch:
			finishResult(done, ok)
			return
		default:
		}
		_, _ = shutdownAndDetach()
		onFailed(errors.New("TTS connection closed before completion"))
	case <-ctx.Done():
		_, _ = shutdownAndDetach()
		onFailed(ctx.Err())
	case <-timer.C:
		_, _ = shutdownAndDetach()
		onFailed(errors.New("Wait timeout"))
	}
}

func (tts *TTS) params(param any) (*userParam, error) {
	p, ok := param.(*userParam)
	if !ok {
		return nil, errors.New("invalid params")
	}
	return p, nil
}

// onTaskFailed 任务失败事件回调
func (tts *TTS) onTaskFailed(text string, param any) {}

// onSynthesisResult 音频流回调
func (tts *TTS) onSynthesisResult(data []byte, param any) {
	p, err := tts.params(param)
	if err != nil {
		log.Println(err)
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.active || p.writeErr != nil || p.Writer == nil {
		return
	}
	if p.maxBytes > 0 && p.written+len(data) > p.maxBytes {
		p.writeErr = errors.Errorf("tts audio exceeds limit of %d bytes", p.maxBytes)
		return
	}
	n, err := p.Writer.Write(data)
	p.written += n
	if err != nil {
		p.writeErr = err
	}
}

// onCompleted 完成事件回调
func (tts *TTS) onCompleted(text string, param any) {}

// onClose 关闭链接事件回调
func (tts *TTS) onClose(param any) {
	if p, err := tts.params(param); err == nil {
		p.markClosed()
	}
}

// 实现 TextSpeechConverter 接口

// ConvertTextToSpeech 将文本转换为语音
func (tts *TTS) ConvertTextToSpeech(ctx context.Context, text string) (*driver.Speech, error) {
	return tts.convertWithVoiceFormat(ctx, text, tts.config.Voice, tts.config.Format)
}

func (tts *TTS) convertWithVoiceFormat(ctx context.Context, text, voice, format string) (*driver.Speech, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	tts.callMu.Lock()
	defer tts.callMu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if tts.param != nil {
		tts.param.reset(nil, maxTTSAudioBytes)
		tts.Reader = tts.param.buf
	}

	ch, err := tts.startWithVoiceFormat(text, voice, format)
	if err != nil {
		if tts.param != nil {
			_, _ = tts.param.detach()
		}
		return nil, err
	}

	speech := &driver.Speech{}
	var convertErr error

	tts.WaitContext(ctx, ch, func(reader io.Reader) {
		path, genErr := helper.GenerateFilePath(".wav")
		if genErr != nil {
			convertErr = genErr
			return
		}
		if uploadErr := fs.Upload(
			ctx,
			tts.storage.FS(),
			path,
			reader,
			fs.WithContentType("audio/wav"),
		); uploadErr != nil {
			convertErr = uploadErr
			return
		}

		speech.Format = format
		if audioURL, urlErr := tts.storage.URL(ctx, path); urlErr == nil {
			speech.AudioURL = audioURL
		} else {
			speech.AudioURL = path
		}
		speech.Duration = 0
	}, func(err error) {
		convertErr = err
	})

	if convertErr != nil {
		return nil, convertErr
	}

	return speech, nil
}

// ConvertTextToSpeechWithConfig 使用自定义配置将文本转换为语音（不修改共享配置，避免并发竞态）
func (tts *TTS) ConvertTextToSpeechWithConfig(
	ctx context.Context,
	text string,
	config driver.SpeechSynthesisConfig,
) (*driver.Speech, error) {
	voice := tts.config.Voice
	if config.Voice != "" {
		voice = config.Voice
	}
	format := tts.config.Format
	if config.Format != "" {
		format = config.Format
	}
	return tts.convertWithVoiceFormat(ctx, text, voice, format)
}

// ConvertTextToSpeechStream 将文本转换为语音并直接写入目标流，避免整段音频缓存在内存中。
func (tts *TTS) ConvertTextToSpeechStream(ctx context.Context, text string, writer io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	tts.callMu.Lock()
	defer tts.callMu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	if tts.param != nil {
		tts.param.reset(writer, 0)
	}

	ch, err := tts.startWithVoiceFormat(text, tts.config.Voice, tts.config.Format)
	if err != nil {
		if tts.param != nil {
			_, _ = tts.param.detach()
		}
		return err
	}

	var convertErr error
	tts.WaitContext(ctx, ch, func(_ io.Reader) {}, func(err error) {
		convertErr = err
	})

	return convertErr
}

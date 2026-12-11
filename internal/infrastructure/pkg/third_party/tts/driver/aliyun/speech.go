package aliyun

import (
	"context"
	"io"
	"log"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	nls "github.com/aliyun/alibabacloud-nls-go-sdk"
	"github.com/bytedance/sonic"
	"github.com/gorilla/websocket"
	"github.com/pkg/errors"

	"github.com/goairix/app/internal/infrastructure/pkg/helper"
	"github.com/goairix/app/internal/infrastructure/pkg/third_party/tts/driver"
)

type SpeechResult struct {
	Header struct {
		Namespace  string `json:"namespace"`
		Name       string `json:"name"`
		Status     int    `json:"status"`
		MessageID  string `json:"message_id"`
		TaskID     string `json:"task_id"`
		StatusText string `json:"status_text"`
	} `json:"header"`
	Payload struct {
		Result   string `json:"result"`
		Duration int    `json:"duration"`
	} `json:"payload"`
}

// recognition contains the SDK operations on an already connected stream.
type recognition interface {
	SendAudioData([]byte) error
	Stop() (chan bool, error)
	Shutdown()
}

// recognitionStream owns one SDK socket, shared by its writer and shutdown.
type recognitionStream struct {
	recognition
	once sync.Once
}

func (stream *recognitionStream) close() { stream.once.Do(stream.Shutdown) }

const (
	maxSpeechAudioBytes = 32 << 20 // 32 MiB 单次语音识别输入上限
	speechChunkBytes    = 3200     // 100ms @ 16kHz 16-bit mono PCM
)

// Speech 阿里云语音识别实现
type Speech struct {
	active           atomic.Pointer[recognitionStream]
	resultChannel    chan *driver.Text
	errorChannel     chan error
	connectionToken  string
	appKey           string
	url, format      string
	logger           *nls.NlsLogger
	writeMu          sync.Mutex // 保护同步音频发送与 Stop 写操作
	chanMu           sync.Mutex // 保护结果/错误通道及初始化状态，不跨网络 I/O 持有
	initCompleteChan chan struct{}
}

// NewSpeech 创建阿里云语音识别实例
func (service *Service) NewSpeech(ctx context.Context) (*Speech, error) {
	token, err := service.GetToken(ctx)
	if err != nil {
		return nil, err
	}

	logger := nls.NewNlsLogger(os.Stderr, "SpeechRecognition: ", log.LstdFlags|log.Lmicroseconds)

	endpoint := service.RecognitionURL
	if endpoint == "" {
		endpoint = nls.DEFAULT_URL
	}
	return &Speech{
		url:             endpoint,
		format:          service.Config.ThirdParty.TTS.SpeechVoiceFormat,
		connectionToken: token.Token.Id,
		appKey:          service.Config.ThirdParty.TTS.Provider.Aliyun.AppKey,
		logger:          logger,
	}, nil
}

// ConvertSpeechToText 实现一次性语音转文字
func (s *Speech) ConvertSpeechToText(ctx context.Context, reader io.Reader) (*driver.Text, error) {
	// 限制读取上限，防止超大音频导致 OOM。
	audioData, err := io.ReadAll(io.LimitReader(reader, maxSpeechAudioBytes+1))
	if err != nil {
		return nil, err
	}
	if len(audioData) > maxSpeechAudioBytes {
		return nil, errors.Errorf("audio payload exceeds limit of %d bytes", maxSpeechAudioBytes)
	}

	// 创建上下文，设置超时
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	// 启动流式识别
	textChan, errChan, err := s.StartStreamRecognition(ctx, driver.SpeechRecognitionConfig{
		Format:                      s.format,
		SampleRate:                  16000,
		EnableIntermediateResult:    false,
		EnablePunctuationPrediction: true,
		EnableITN:                   true,
	})
	if err != nil {
		return nil, err
	}

	// 确保资源清理使用未取消上下文，避免超时后无法关闭连接。
	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cleanupCancel()
		_ = s.StopStreamRecognition(cleanupCtx)
	}()

	// 等待初始化完成再发送音频
	initTimer := time.NewTimer(5 * time.Second)
	select {
	case <-s.GetInitCompleteChan():
		initTimer.Stop()
	case initErr, ok := <-errChan:
		initTimer.Stop()
		if ok && initErr != nil {
			return nil, initErr
		}
		return nil, errors.New("语音识别初始化中断")
	case <-ctx.Done():
		initTimer.Stop()
		return nil, ctx.Err()
	case <-initTimer.C:
		return nil, errors.New("语音识别初始化超时")
	}

	// 提前启动结果消费协程，再分块发送并通知停止，避免结果通道阻塞或提前关连接丢结果。
	resultChan := make(chan *driver.Text, 1)
	locErrChan := make(chan error, 1)

	go func() {
		var finalResult *driver.Text
		for {
			select {
			case result, ok := <-textChan:
				if !ok {
					if finalResult != nil {
						resultChan <- finalResult
					} else {
						locErrChan <- errors.New("语音识别连接已关闭")
					}
					return
				}
				if result.IsEnd {
					if result.Content == "" && finalResult != nil {
						finalResult.IsEnd = true
						resultChan <- finalResult
					} else {
						resultChan <- result
					}
					return
				}
				finalResult = result
			case taskErr, ok := <-errChan:
				if !ok {
					// 通道关闭时可能仍有未消费的最终识别结果在 textChan 中，继续排空 textChan。
					errChan = nil
					continue
				}
				locErrChan <- taskErr
				return
			case <-ctx.Done():
				locErrChan <- errors.New("识别超时")
				return
			}
		}
	}()

	// 分块发送音频数据
	for offset := 0; offset < len(audioData); offset += speechChunkBytes {
		end := min(offset+speechChunkBytes, len(audioData))
		if err = s.SendAudioStream(ctx, audioData[offset:end]); err != nil {
			return nil, err
		}
	}

	// 发送 StopRecognition 并等待服务端回传 RecognitionCompleted 后再由 defer 关闭连接，避免丢失最终识别结果。
	if err = s.finishRecognition(ctx); err != nil {
		return nil, err
	}

	// 等待最终结果或错误
	select {
	case result := <-resultChan:
		return result, nil
	case err = <-locErrChan:
		return nil, err
	case <-ctx.Done():
		return nil, errors.New("识别超时")
	}
}

// StartStreamRecognition 开始流式语音识别
func (s *Speech) StartStreamRecognition(
	ctx context.Context,
	config driver.SpeechRecognitionConfig,
) (chan *driver.Text, chan error, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if s.active.Load() != nil {
		return nil, nil, errors.New("语音识别已经启动")
	}

	// 创建连接配置
	connConfig := nls.NewConnectionConfigWithToken(s.url, s.appKey, s.connectionToken)

	// 在不跨网络建连持有 chanMu 的前提下初始化通道，避免回调争抢锁。
	resultCh := make(chan *driver.Text, 10)
	errorCh := make(chan error, 1)
	initCh := make(chan struct{}, 1)
	s.chanMu.Lock()
	s.resultChannel = resultCh
	s.errorChannel = errorCh
	s.initCompleteChan = initCh
	s.chanMu.Unlock()

	// 创建语音识别实例
	recognition, err := nls.NewSpeechRecognition(
		connConfig,
		s.logger,
		s.onTaskFailed,
		s.onStarted,
		s.onResultChanged,
		s.onCompleted,
		s.onClose,
		nil,
	)
	if err != nil {
		s.closeChannels()
		return nil, nil, err
	}

	// 设置识别参数
	param := nls.DefaultSpeechRecognitionParam()
	if config.Format != "" {
		param.Format = config.Format
	}
	if config.SampleRate > 0 {
		param.SampleRate = config.SampleRate
	}
	param.EnableIntermediateResult = config.EnableIntermediateResult
	param.EnablePunctuationPrediction = config.EnablePunctuationPrediction
	param.EnableInverseTextNormalization = config.EnableITN

	// 在独立协程中执行同步建连，避免与 SDK 的 nls.conn 发生无锁竞态，同时允许调用方及时响应 ctx 取消。
	started := make(chan error, 1)
	go func() {
		_, startErr := recognition.Start(param, nil)
		started <- startErr
	}()

	select {
	case err = <-started:
		if err != nil {
			recognition.Shutdown()
			s.closeChannels()
			return nil, nil, err
		}
	case <-ctx.Done():
		go func() {
			<-started
			recognition.Shutdown()
		}()
		s.closeChannels()
		return nil, nil, ctx.Err()
	}

	s.active.Store(&recognitionStream{recognition: recognition})

	return resultCh, errorCh, nil
}

// finishRecognition 向服务端发送 StopRecognition 并等待 RecognitionCompleted 信号（不提前关闭连接）。
func (s *Speech) finishRecognition(ctx context.Context) error {
	s.writeMu.Lock()
	stream := s.active.Load()
	if stream == nil {
		s.writeMu.Unlock()
		return errors.New("语音识别未启动")
	}
	stopCh, err := stream.Stop()
	s.writeMu.Unlock()
	if err != nil {
		return err
	}
	if stopCh == nil {
		return nil
	}
	select {
	case <-stopCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func isTerminalConnError(err error) bool {
	return errors.Is(err, net.ErrClosed) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, websocket.ErrCloseSent)
}

// SendAudioStream 发送音频流数据
func (s *Speech) SendAudioStream(ctx context.Context, data []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	stream := s.active.Load()
	if stream == nil {
		return errors.New("语音识别未启动")
	}

	// 发送音频数据，最多重试3次，重试间隔响应 ctx 取消。
	var err error
	for i := 0; i < 3; i++ {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		err = stream.SendAudioData(data)
		if err == nil {
			return nil
		}

		// 如果是终态连接错误，不再重试
		if isTerminalConnError(err) {
			break
		}

		if i < 2 {
			timer := time.NewTimer(10 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
	}

	return err
}

// StopStreamRecognition 停止流式语音识别
func (s *Speech) StopStreamRecognition(ctx context.Context) error {
	stream := s.active.Load()
	if stream == nil {
		return nil
	}

	// The SDK writes both audio and Stop synchronously without a deadline.
	// Closing its socket must be possible while either write holds the write mutex.
	grace, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	interrupt := context.AfterFunc(grace, stream.close)
	defer interrupt()

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.active.Load() != stream {
		return nil
	}

	// 停止发送音频
	_, err := stream.Stop()
	// 即使出错也继续清理资源

	// 关闭连接
	stream.close()
	s.active.Store(nil)

	// 主动推送结束标记并关闭通道，防止 SDK 未回调 onClose 时消费者永久阻塞。
	s.chanMu.Lock()
	if s.resultChannel != nil {
		select {
		case s.resultChannel <- &driver.Text{
			Content: "",
			IsEnd:   true,
		}:
		default:
			if s.logger != nil {
				s.logger.Printf("Failed to send final result to channel after stop")
			}
		}
		close(s.resultChannel)
		s.resultChannel = nil
	}
	if s.errorChannel != nil {
		close(s.errorChannel)
		s.errorChannel = nil
	}
	s.chanMu.Unlock()

	return err
}

func (s *Speech) closeChannels() {
	s.chanMu.Lock()
	if s.resultChannel != nil {
		close(s.resultChannel)
		s.resultChannel = nil
	}
	if s.errorChannel != nil {
		close(s.errorChannel)
		s.errorChannel = nil
	}
	s.chanMu.Unlock()
}

func (s *Speech) GetInitCompleteChan() chan struct{} {
	s.chanMu.Lock()
	defer s.chanMu.Unlock()
	return s.initCompleteChan
}

// 回调函数

func (s *Speech) onTaskFailed(text string, param any) {
	s.chanMu.Lock()
	defer s.chanMu.Unlock()

	if s.errorChannel != nil {
		select {
		case s.errorChannel <- errors.New(text):
		default:
			if s.logger != nil {
				s.logger.Printf("Failed to send error to channel: %s", text)
			}
		}
	}
}

func (s *Speech) onStarted(text string, param any) {
	s.chanMu.Lock()
	defer s.chanMu.Unlock()
	if s.logger != nil {
		s.logger.Printf("Recognition started: %s", text)
	}

	if s.initCompleteChan != nil {
		select {
		case s.initCompleteChan <- struct{}{}:
		default:
		}
	}
}

func (s *Speech) onResultChanged(text string, param any) {
	var result SpeechResult
	if err := sonic.Unmarshal(helper.StringToBytes(text), &result); err != nil {
		if s.logger != nil {
			s.logger.Printf("Failed to parse result JSON: %v", err)
		}
		return
	}

	s.chanMu.Lock()
	defer s.chanMu.Unlock()
	if s.resultChannel != nil {
		select {
		case s.resultChannel <- &driver.Text{
			Content: result.Payload.Result,
			IsEnd:   false,
		}:
		default:
			if s.logger != nil {
				s.logger.Printf("Failed to send intermediate result to channel")
			}
		}
	}
}

func (s *Speech) onCompleted(text string, param any) {
	var result SpeechResult
	if err := sonic.Unmarshal(helper.StringToBytes(text), &result); err != nil {
		if s.logger != nil {
			s.logger.Printf("Failed to parse result JSON: %v", err)
		}
		return
	}

	s.chanMu.Lock()
	defer s.chanMu.Unlock()
	if s.resultChannel != nil {
		select {
		case s.resultChannel <- &driver.Text{
			Content: result.Payload.Result,
			IsEnd:   true,
		}:
		default:
			if s.logger != nil {
				s.logger.Printf("Failed to send final result to channel")
			}
		}
	}
}

func (s *Speech) onClose(param any) {
	s.closeChannels()
	if s.logger != nil {
		s.logger.Printf("Connection closed")
	}
}

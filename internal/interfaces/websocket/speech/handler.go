package speech

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/bytedance/sonic"

	"github.com/goairix/app/internal/infrastructure/pkg/logger"
	"github.com/goairix/app/internal/infrastructure/pkg/third_party/tts/driver"
	"github.com/goairix/app/internal/infrastructure/pkg/websocket/message"
)

// SpeechMessage carries a streaming recognition command.
type SpeechMessage struct {
	Action string `json:"action"`
	Data   string `json:"data"`
}

// SpeechResult is the protocol payload for partial and final transcripts.
type SpeechResult struct {
	Content string `json:"content"`
	IsEnd   bool   `json:"is_end"`
}

// HandleSpeechMessage starts or stops the stream associated with this connection.
func (m *Manager) HandleSpeechMessage(ctx context.Context, id string, body json.RawMessage) error {
	var msg SpeechMessage
	if err := sonic.Unmarshal(body, &msg); err != nil {
		return err
	}
	switch msg.Action {
	case "start":
		if err := m.start(ctx, id); err != nil {
			return err
		}
		return m.sendResult(id, SpeechResult{})
	case "stop":
		if s := m.lookup(id); s != nil {
			s.cancel()
			<-s.done
			return m.sendResult(id, SpeechResult{IsEnd: true})
		}
		return nil
	default:
		return fmt.Errorf("未知的语音消息动作: %s", msg.Action)
	}
}

func (m *Manager) start(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.lookup(id) != nil {
		return nil
	}
	streamCtx, cancel := context.WithCancel(ctx)
	converter, err := m.create(streamCtx)
	if err != nil {
		cancel()
		return err
	}
	results, failures, err := converter.StartStreamRecognition(streamCtx, driver.SpeechRecognitionConfig{
		Format:                      m.format,
		SampleRate:                  16000,
		EnableIntermediateResult:    true,
		EnablePunctuationPrediction: true,
		EnableITN:                   true,
	})
	if err != nil {
		cancel()
		return err
	}
	s := &session{
		converter: converter,
		cancel:    cancel,
		done:      make(chan struct{}),
	}
	m.mu.Lock()
	m.sessions[id] = s
	m.mu.Unlock()
	go func() {
		m.listen(streamCtx, id, results, failures)
		cancel()
		if err := converter.StopStreamRecognition(context.WithoutCancel(ctx)); err != nil {
			logger.Error(ctx, "停止语音识别失败", logger.ErrorField(err))
		}
		m.mu.Lock()
		delete(m.sessions, id)
		close(s.done)
		m.mu.Unlock()
	}()

	initTimer := time.NewTimer(5 * time.Second)
	defer initTimer.Stop()
	select {
	case <-ctx.Done():
		s.cancel()
		<-s.done
		return ctx.Err()
	case <-converter.GetInitCompleteChan():
	case <-s.done:
		return fmt.Errorf("语音识别已结束")
	case <-initTimer.C:
		logger.Warn(ctx, "等待语音识别初始化完成超时")
		s.cancel()
		<-s.done
		return fmt.Errorf("语音识别初始化超时")
	}
	return nil
}

func (m *Manager) sendResult(id string, result SpeechResult) error {
	payload, err := sonic.Marshal(result)
	if err != nil {
		return err
	}
	return m.send(id, message.TypeMessage, string(payload))
}

func (m *Manager) listen(ctx context.Context, id string, results <-chan *driver.Text, failures <-chan error) {
	for {
		select {
		case <-ctx.Done():
			return
		case text, ok := <-results:
			if !ok {
				return
			}
			if err := m.sendResult(id, SpeechResult{
				Content: text.Content,
				IsEnd:   text.IsEnd,
			}); err != nil {
				logger.Error(ctx, "发送识别结果失败", logger.ErrorField(err))
				return
			}
			if text.IsEnd {
				return
			}
		case err, ok := <-failures:
			if !ok {
				// 错误通道先关闭时继续排空 results 中可能已缓冲的最终识别结果。
				failures = nil
				continue
			}
			if sendErr := m.send(
				id,
				message.TypeError,
				fmt.Sprintf("语音识别错误: %s", err),
			); sendErr != nil {
				logger.Error(ctx, "发送错误消息失败", logger.ErrorField(sendErr))
			}
			return
		}
	}
}

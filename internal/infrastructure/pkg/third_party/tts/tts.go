package tts

import (
	"context"

	"github.com/pkg/errors"

	"github.com/goairix/app/internal/infrastructure/pkg/storage"
	"github.com/goairix/app/internal/infrastructure/pkg/third_party/tts/driver"
	"github.com/goairix/app/internal/infrastructure/pkg/third_party/tts/driver/aliyun"
)

// CreateTextToSpeech 创建文字转语音服务
func CreateTextToSpeech(
	ctx context.Context,
	provider driver.Provider,
	config driver.TTSConfig,
	service *aliyun.Service,
	fs *storage.Storage,
) (driver.TextSpeechConverter, error) {
	if provider == driver.ProviderAliyun {
		return service.NewTTS(ctx, config, fs)
	}
	return nil, errors.New("文字转语音服务提供商类型错误")
}

// CreateSpeechToText 创建语音转文字服务
func CreateSpeechToText(
	ctx context.Context,
	provider driver.Provider,
	service *aliyun.Service,
) (driver.SpeechTextConverter, error) {
	if provider == driver.ProviderAliyun {
		return service.NewSpeech(ctx)
	}
	return nil, errors.New("语音转文字服务提供商类型错误")
}

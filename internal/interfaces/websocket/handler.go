package websocket

import (
	"context"
	"encoding/json"

	"github.com/bytedance/sonic"

	"github.com/goairix/app/internal/interfaces/websocket/speech"
)

// MessageBody wraps each text message sent over the WebSocket.
type MessageBody struct {
	Type string          `json:"type"`
	Body json.RawMessage `json:"body"`
}

// Handlers dispatch text commands and binary audio to this listener's manager.
type Handlers struct{ *speech.Manager }

func (h Handlers) Text(ctx context.Context, clientID, _ string, data []byte) error {
	var msg MessageBody
	if err := sonic.Unmarshal(data, &msg); err != nil {
		return err
	}
	if msg.Type == "speech" {
		return h.HandleSpeechMessage(ctx, clientID, msg.Body)
	}
	return nil
}

func (h Handlers) Binary(ctx context.Context, clientID, _ string, data []byte) error {
	return h.SendAudioData(ctx, clientID, data)
}

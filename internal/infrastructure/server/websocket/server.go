package websocket

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/cache"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/resource"
	"github.com/goairix/app/internal/infrastructure/pkg/third_party/tts"
	"github.com/goairix/app/internal/infrastructure/pkg/third_party/tts/driver"
	"github.com/goairix/app/internal/infrastructure/pkg/third_party/tts/driver/aliyun"
	"github.com/goairix/app/internal/infrastructure/pkg/websocket"
	webSocket "github.com/goairix/app/internal/interfaces/websocket"
	"github.com/goairix/app/internal/interfaces/websocket/speech"
)

// Server owns the HTTP listener, upgraded connections and recognition sessions.
type Server struct {
	config    *config.Config
	hub       *websocket.Hub
	cloud     *aliyun.Service
	cancel    context.CancelFunc
	wsServer  *http.Server
	serveDone chan struct{}
	addr      string
}

// NewServer freezes the startup configuration and token cache for this listener.
func NewServer(cfg *config.Config, ws *webSocket.WebSocket, tokens cache.Cache) *Server {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		config: cfg,
		cancel: cancel,
		addr:   net.JoinHostPort(cfg.Server.WebSocket.Host, strconv.Itoa(cfg.Server.WebSocket.Port)),
	}
	if cfg.ThirdParty.TTS.SpeechProvider == string(driver.ProviderAliyun) {
		s.cloud = &aliyun.Service{
			Config: cfg,
			Tokens: tokens,
		}
	}
	tracer := noop.NewTracerProvider().Tracer("")
	if cfg.Monitor.IsEnabled() {
		tracer = otel.Tracer(resource.ServiceName(cfg) + ".websocket")
	}
	s.hub = websocket.NewHub(tracer)
	sessions := speech.NewManager(
		cfg.ThirdParty.TTS.SpeechVoiceFormat,
		func(ctx context.Context) (driver.SpeechTextConverter, error) {
			return tts.CreateSpeechToText(
				ctx,
				driver.Provider(cfg.ThirdParty.TTS.SpeechProvider),
				s.cloud,
			)
		},
		s.hub.SendMessage,
	)
	handlers := webSocket.Handlers{Manager: sessions}
	mux := http.NewServeMux()
	mux.HandleFunc("/ws/v1/message", func(w http.ResponseWriter, r *http.Request) {
		s.hub.Serve(w, r, ws.Authenticate, handlers)
	})
	s.wsServer = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 3 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	return s
}

func (s *Server) IsEnabled() bool { return s.config.Server.WebSocket.Enabled }

func (s *Server) Name() string { return "WebSocket" }

// Start listens before returning and runs the HTTP server in the background.
func (s *Server) Start() error {
	listener, err := net.Listen("tcp", s.addr)
	if err != nil {
		return err
	}
	s.addr = listener.Addr().String()
	if s.config.Monitor.IsEnabled() {
		s.hub.InitMetrics()
	}
	s.serveDone = make(chan struct{})
	go func() {
		defer close(s.serveDone)
		if err := s.wsServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("serve websocket", "error", err)
		}
	}()
	return nil
}

// Addr returns the bound address after Start, including an assigned ephemeral port.
func (s *Server) Addr() string { return s.addr }

// Stop rejects new handshakes, gracefully drains upgraded connections (flushing queued
// responses and sending RFC 6455 1001 CloseGoingAway), closes the listener, and joins
// all client workers. A caller can retry with a fresh context after a deadline.
func (s *Server) Stop(ctx context.Context) error {
	done := s.hub.Drain(ctx)
	s.cancel()
	var err error
	if e := s.wsServer.Shutdown(ctx); e != nil {
		err = errors.Join(err, e, s.wsServer.Close())
	}
	// Shutdown can finish before Serve has registered its listener.
	if s.serveDone != nil {
		select {
		case <-s.serveDone:
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		}
	}
	select {
	case <-done:
		return err
	case <-ctx.Done():
		return errors.Join(err, ctx.Err())
	}
}

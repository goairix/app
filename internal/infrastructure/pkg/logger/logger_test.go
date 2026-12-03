package logger_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/log/logtest"
	"go.uber.org/zap"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/logger"
)

type flushRecorder struct {
	*logtest.Recorder
	flushes int
}

func (r *flushRecorder) ForceFlush(ctx context.Context) error {
	r.flushes++
	return ctx.Err()
}

func TestZapOutputs(t *testing.T) {
	prev := otel.GetLoggerProvider()
	t.Cleanup(func() { otel.SetLoggerProvider(prev) })
	for _, enabled := range []bool{false, true} {
		name := "local"
		if enabled {
			name = "dual"
		}
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			// Keep a live provider even when export is off to check the app's switch.
			rec := &flushRecorder{Recorder: logtest.NewRecorder()}
			otel.SetLoggerProvider(rec)
			cfg := &config.Config{App: config.AppConfig{Name: "orders", Debug: true}}
			cfg.Monitor.Log.OtlpEnabled = enabled
			require.NoError(t, logger.InitLogger(cfg))
			raw := logger.ZapLogger().Named("worker").With(zap.Int("worker_id", 7))
			raw.Debug("worker ready")
			require.PanicsWithValue(t, "worker panic", func() { logger.Panic(t.Context(), "worker panic") })

			data, err := os.ReadFile(filepath.Join(config.LogPath, "orders.log"))
			require.NoError(t, err)
			require.Contains(t, string(data), `"msg":"worker ready"`)
			require.Contains(t, string(data), `"msg":"worker panic"`)
			snapshot := rec.Result()
			if !enabled {
				require.Empty(t, snapshot)
				require.Zero(t, rec.flushes)
				return
			}
			require.Len(t, snapshot[logtest.Scope{Name: "worker"}], 1)
			require.Len(t, snapshot[logtest.Scope{Name: "github.com/goairix/app"}], 1)
			require.Equal(t, 1, rec.flushes)
		})
	}
}

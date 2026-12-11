package telemetry_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	logpb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	metricpb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	tracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/logger"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/metrics"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/trace"
)

func TestDisabledMonitorIgnoresConfiguredExporters(t *testing.T) {
	cfg := &config.Config{Monitor: config.Monitor{Enabled: new(false)}}
	// Every exporter rejects this protocol if construction is attempted.
	cfg.Monitor.Tracer.OtlpEnabled, cfg.Monitor.Tracer.OtlpProtocol = true, "invalid"
	cfg.Monitor.Metrics.OtlpEnabled, cfg.Monitor.Metrics.OtlpProtocol = true, "invalid"
	cfg.Monitor.Log.OtlpEnabled, cfg.Monitor.Log.OtlpProtocol = true, "invalid"
	monitor, err := telemetry.InitMonitor(t.Context(), cfg)
	require.NoError(t, err)
	require.Nil(t, monitor)
}

func TestConfiguredTransports(t *testing.T) {
	previous := config.Current()
	t.Cleanup(func() { config.Publish(previous) })
	// Each endpoint verifies both the service resource and the application payload.
	check := func(body []byte, signal string) {
		if !bytes.Contains(body, []byte("checkout-service")) ||
			!bytes.Contains(body, []byte("checkout."+signal)) {
			t.Errorf("missing service or %s payload", signal)
		}
	}
	logs := make(chan *logpb.ExportLogsServiceRequest, 8)
	received := make(chan string, 16)
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		signal := strings.TrimPrefix(r.URL.Path, "/v1/")
		check(data, signal)
		if signal == "logs" {
			var req logpb.ExportLogsServiceRequest
			if err := proto.Unmarshal(data, &req); err != nil {
				t.Error(err)
			}
			logs <- &req
		}
		received <- "http/" + signal
		w.Header().Set("Content-Type", "application/x-protobuf")
	}))
	defer httpServer.Close()

	g := grpc.NewServer(grpc.UnaryInterceptor(func(
		_ context.Context,
		req any,
		_ *grpc.UnaryServerInfo,
		_ grpc.UnaryHandler,
	) (any, error) {
		var signal string
		switch v := req.(type) {
		case *tracepb.ExportTraceServiceRequest:
			signal = "traces"
		case *metricpb.ExportMetricsServiceRequest:
			signal = "metrics"
		case *logpb.ExportLogsServiceRequest:
			signal = "logs"
			logs <- v
		}
		data, err := proto.Marshal(req.(proto.Message))
		if err != nil {
			return nil, err
		}
		check(data, signal)
		received <- "grpc/" + signal
		return &emptypb.Empty{}, nil
	}))
	tracepb.RegisterTraceServiceServer(g, &tracepb.UnimplementedTraceServiceServer{})
	metricpb.RegisterMetricsServiceServer(g, &metricpb.UnimplementedMetricsServiceServer{})
	logpb.RegisterLogsServiceServer(g, &logpb.UnimplementedLogsServiceServer{})
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	serveErr := make(chan error, 1)
	go func() { serveErr <- g.Serve(l) }()
	defer func() {
		g.Stop()
		if err := <-serveErr; err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			t.Error(err)
		}
	}()

	for _, tc := range []struct {
		name, protocol, endpoint string
		grpcMetrics              bool
	}{
		{
			"default HTTP",
			"",
			httpServer.URL,
			false,
		},
		{
			"gRPC",
			"grpc",
			"http://" + l.Addr().String(),
			false,
		},
		{
			"metrics environment override",
			"http/protobuf",
			httpServer.URL,
			true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if tc.grpcMetrics {
				t.Setenv("MONITOR_METRICS_OTLP_PROTOCOL", "grpc")
				t.Setenv("MONITOR_METRICS_OTLP_ENDPOINT", "http://"+l.Addr().String())
			}
			var settings strings.Builder
			settings.WriteString("app:\n  name: checkout-service\nmonitor:\n")
			for _, signal := range []string{"tracer", "metrics", "log"} {
				fmt.Fprintf(
					&settings,
					"  %s:\n    otlp_enabled: true\n    otlp_endpoint: %s\n",
					signal,
					tc.endpoint,
				)
				if tc.protocol != "" {
					fmt.Fprintf(&settings, "    otlp_protocol: %s\n", tc.protocol)
				}
			}
			path := filepath.Join(t.TempDir(), "config.yaml")
			require.NoError(t, os.WriteFile(path, []byte(settings.String()), 0600))
			cfg, err := config.Load(path)
			require.NoError(t, err)
			defer func() { assert.NoError(t, cfg.Close()) }()
			m, err := telemetry.InitMonitor(t.Context(), cfg.Config)
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			defer func() { assert.NoError(t, m.Shutdown(ctx)) }()
			spanCtx, span := trace.Tracer().Start(ctx, "checkout.traces")
			counter, err := metrics.Meter().Int64Counter("checkout.metrics")
			require.NoError(t, err)
			counter.Add(spanCtx, 1)
			closeLog, err := logger.InitLogger(cfg.Config)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, closeLog()) })
			logger.Debug(spanCtx, "filtered debug")
			logger.Info(spanCtx, "checkout.logs", logger.AddField("order", 42))
			require.NoError(t, logger.ZapLogger().Sync())
			var local struct {
				Message string `json:"msg"`
				Level   string
				Order   int
				TraceID string `json:"trace_id"`
				SpanID  string `json:"span_id"`
			}
			data, err := os.ReadFile(filepath.Join(config.LogPath, "checkout-service.log"))
			require.NoError(t, err)
			require.NoError(t, json.Unmarshal(data, &local))
			sc := span.SpanContext()
			require.Equal(t, "checkout.logs", local.Message)
			require.Equal(t, "INFO", local.Level)
			require.Equal(t, 42, local.Order)
			require.Equal(t, sc.TraceID().String(), local.TraceID)
			require.Equal(t, sc.SpanID().String(), local.SpanID)
			span.End()
			require.NoError(t, m.Shutdown(ctx))
			transport := "http/"
			if tc.protocol == "grpc" {
				transport = "grpc/"
			}
			want := map[string]bool{transport + "traces": true, transport + "logs": true}
			if tc.grpcMetrics {
				want["grpc/metrics"] = true
			} else {
				want[transport+"metrics"] = true
			}
			for len(want) > 0 {
				select {
				case signal := <-received:
					if !want[signal] {
						t.Fatalf("unexpected %q, waiting for %v", signal, want)
					}
					delete(want, signal)
				case <-ctx.Done():
					t.Fatalf("missing exports %v", want)
				}
			}
			select {
			case req := <-logs:
				require.Len(t, req.GetResourceLogs(), 1)
				scopes := req.GetResourceLogs()[0].GetScopeLogs()
				require.Len(t, scopes, 1)
				records := scopes[0].GetLogRecords()
				require.Len(t, records, 1)
				record := records[0]
				require.Equal(t, local.Message, record.GetBody().GetStringValue())
				require.Equal(t, "info", record.GetSeverityText())
				require.Equal(t, local.TraceID, hex.EncodeToString(record.GetTraceId()))
				require.Equal(t, local.SpanID, hex.EncodeToString(record.GetSpanId()))
				for _, attr := range record.GetAttributes() {
					if attr.GetKey() == "order" {
						require.EqualValues(t, local.Order, attr.GetValue().GetIntValue())
						return
					}
				}
				t.Error("missing order attribute")
			default:
				t.Error("missing OTLP log request")
			}
		})
	}
}

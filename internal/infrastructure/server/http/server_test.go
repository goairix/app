package http

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/goairix/app/internal/infrastructure/config"
	httpInterfaces "github.com/goairix/app/internal/interfaces/http"
)

func TestDisabledMonitorServesHTTPWithLocalTraceID(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	prev := otel.GetTracerProvider()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	otel.SetTracerProvider(provider)
	t.Cleanup(func() { otel.SetTracerProvider(prev) })

	cfg := &config.Config{Monitor: config.Monitor{Enabled: new(false)}}
	cfg.Server.HTTP.Host = "127.0.0.1"
	s := NewServer(cfg, &httpInterfaces.HandlerRegistry{}, nil)
	require.NoError(t, s.Start())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		require.NoError(t, s.Stop(ctx))
	})

	resp, err := http.Get("http://" + s.Addr() + "/health")
	require.NoError(t, err)
	defer func() { require.NoError(t, resp.Body.Close()) }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.JSONEq(t, `{"status":"ok"}`, string(body))
	_, err = trace.TraceIDFromHex(resp.Header.Get("X-Trace-Id"))
	require.NoError(t, err)
	require.Empty(t, recorder.Ended())
}

func TestLocalStaticRoot(t *testing.T) {
	t.Chdir(t.TempDir())
	require.NoError(t, os.Mkdir("uploads", 0o700))
	require.NoError(t, os.WriteFile("uploads/test.txt", []byte("default"), 0o600))
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "test.txt"), []byte("custom"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".fs/tmp"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".fs/tmp/secret.txt"), []byte("internal"), 0o600))
	require.NoError(t, os.WriteFile("private.txt", []byte("private"), 0o600))

	for _, tc := range []struct {
		name, root, want string
		enabled          *bool
	}{
		{"custom", root, "custom", new(true)},
		{"implicit switch", root, "custom", nil},
		{"default root", "", "default", nil},
		{"disabled", root, "", new(false)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Server.HTTP.Host = "127.0.0.1"
			cfg.Storage.Enabled = tc.enabled
			cfg.Storage.Driver = "local"
			cfg.Storage.Local.StaticEnabled = true
			cfg.Storage.Local.RootPath = tc.root
			s := NewServer(cfg, &httpInterfaces.HandlerRegistry{}, nil)
			require.NoError(t, s.Start())
			t.Cleanup(func() { require.NoError(t, s.Stop(context.Background())) })

			get := func(name string) *httptest.ResponseRecorder {
				w := httptest.NewRecorder()
				r := httptest.NewRequest(http.MethodGet, "/uploads/"+name, nil)
				s.Engine().ServeHTTP(w, r)
				return w
			}
			require.Equal(t, http.StatusNotFound, get("private.txt").Code)
			// fs/v2 内部保留目录 .fs/ 禁止通过静态服务访问。
			require.Equal(t, http.StatusNotFound, get(".fs/tmp/secret.txt").Code)
			w := get("test.txt")
			if tc.want == "" {
				require.Equal(t, http.StatusNotFound, w.Code)
				return
			}
			require.Equal(t, http.StatusOK, w.Code)
			require.Equal(t, tc.want, w.Body.String())

			// 验证 HTTP 206 Range 断点读取支持。
			rangeRec := httptest.NewRecorder()
			rangeReq := httptest.NewRequest(http.MethodGet, "/uploads/test.txt", nil)
			rangeReq.Header.Set("Range", "bytes=0-2")
			s.Engine().ServeHTTP(rangeRec, rangeReq)
			require.Equal(t, http.StatusPartialContent, rangeRec.Code)
			require.Equal(t, tc.want[:3], rangeRec.Body.String())
		})
	}
}

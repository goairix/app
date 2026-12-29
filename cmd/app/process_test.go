package app

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// TestOptionalAppProcess runs the same entry point as main in a fresh process.
// Reusing the test executable also instruments the child when go test uses -race.
func TestOptionalAppProcess(t *testing.T) {
	if os.Getenv("APP_TEST_EXECUTE") == "1" {
		Execute()
		return
	}
	for _, scenario := range []string{"health", "invalid health port", "missing SQL", "memory consumer", "HTTP without gateway"} {
		t.Run(scenario, func(t *testing.T) {
			probe := unusedEndpoints(t)
			reservation, err := net.Listen("tcp4", "127.0.0.1:0")
			require.NoError(t, err)
			address := reservation.Addr().String()
			port := strconv.Itoa(reservation.Addr().(*net.TCPAddr).Port)
			require.NoError(t, reservation.Close())
			dir := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(dir, "configs"), 0700))
			settings := fmt.Sprintf(processConfig, probe, probe.Port)
			require.NoError(
				t,
				os.WriteFile(filepath.Join(dir, "configs", "config.yaml"), []byte(settings), 0600),
			)
			statusPath := filepath.Join(dir, "receipt.json")
			env := append(processEnvironment(t, scenario, port), "GOAIRIX_CONFIG_STATUS_FILE="+statusPath)
			executable, err := os.Executable()
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, executable, "-test.run=^TestOptionalAppProcess$")
			cmd.Dir, cmd.Env = dir, env
			output := filepath.Join(dir, "process.log")
			logFile, err := os.Create(output)
			require.NoError(t, err)
			cmd.Stdout, cmd.Stderr = logFile, logFile
			require.NoError(t, cmd.Start())
			require.NoError(t, logFile.Close())
			done := make(chan struct{})
			var exitErr error
			go func() {
				exitErr = cmd.Wait()
				close(done)
			}()
			t.Cleanup(func() {
				cancel()
				<-done
			})
			readOutput := func() string {
				data, err := os.ReadFile(output)
				require.NoError(t, err)
				return string(data)
			}

			if scenario == "invalid health port" {
				<-done
				require.Error(t, exitErr)
				require.NoError(t, ctx.Err(), readOutput())
				require.Contains(t, readOutput(), "Health 服务启动失败")
				require.NoFileExists(t, statusPath)
				return
			}

			if scenario == "missing SQL" {
				<-done
				require.Error(t, exitErr)
				require.NoError(t, ctx.Err(), readOutput())
				require.Contains(t, readOutput(), "panic:")
				require.Contains(t, readOutput(), "http.passport")
				require.Contains(t, readOutput(), "database.enabled")
				reused, err := net.Listen("tcp4", address)
				require.NoError(t, err)
				require.NoError(t, reused.Close())
				return
			}

			tick := time.NewTicker(20 * time.Millisecond)
			defer tick.Stop()
			for !appProcessReady(scenario, dir, address) || !fileExists(statusPath) {
				select {
				case <-done:
					t.Fatalf("app exited before startup (%v)\n%s", exitErr, readOutput())
				case <-ctx.Done():
					t.Fatalf("app startup timed out\n%s", readOutput())
				case <-tick.C:
				}
			}
			if scenario == "health" {
				// 模拟 K8s preStop 调用 loopback POST /-/drain：/readyz 立即返回 503，/livez 仍返回 200。
				client := &http.Client{Timeout: time.Second}
				drainReq, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+address+"/-/drain", nil)
				require.NoError(t, reqErr)
				drainResp, doErr := client.Do(drainReq)
				require.NoError(t, doErr)
				require.NoError(t, drainResp.Body.Close())
				require.Equal(t, http.StatusOK, drainResp.StatusCode)

				readyReq, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+"/readyz", nil)
				require.NoError(t, reqErr)
				readyResp, doErr := client.Do(readyReq)
				require.NoError(t, doErr)
				require.NoError(t, readyResp.Body.Close())
				require.Equal(t, http.StatusServiceUnavailable, readyResp.StatusCode)

				liveReq, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+"/livez", nil)
				require.NoError(t, reqErr)
				liveResp, doErr := client.Do(liveReq)
				require.NoError(t, doErr)
				require.NoError(t, liveResp.Body.Close())
				require.Equal(t, http.StatusOK, liveResp.StatusCode)
			}
			require.NoError(t, cmd.Process.Signal(syscall.SIGTERM))
			<-done
			require.NoError(t, exitErr, readOutput())
			if scenario != "HTTP without gateway" {
				require.NoDirExists(t, filepath.Join(dir, "uploads"))
			}
		})
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// unusedEndpoints counts every connection attempt to dependencies that should stay idle.
func unusedEndpoints(t *testing.T) *net.TCPAddr {
	t.Helper()
	probe, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	var dials atomic.Int32
	probeDone := make(chan struct{})
	go func() {
		defer close(probeDone)
		for {
			conn, err := probe.Accept()
			if err != nil {
				return
			}
			dials.Add(1)
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() {
		_ = probe.Close()
		<-probeDone
		require.Zero(t, dials.Load(), "an unused component dialed the probe")
	})
	return probe.Addr().(*net.TCPAddr)
}

func processEnvironment(t *testing.T, scenario, port string) []string {
	t.Helper()
	if scenario == "invalid health port" {
		port = "65536"
	}
	env := []string{"APP_TEST_EXECUTE=1", "SERVER_HEALTH_PORT=" + port, "SERVER_HTTP_PORT=" + port}
	switch scenario {
	case "health", "invalid health port":
		env = append(env, "SERVER_HEALTH_ENABLED=true")
	case "missing SQL":
		env = append(env, "SERVER_HTTP_ENABLED=true")
	case "memory consumer":
		env = append(env, "SERVER_EVENT_ENABLED=true", "MQ_ENABLED=true", "MQ_DRIVER=memory")
	case "HTTP without gateway":
		dsn, redisAddr := os.Getenv("APP_TEST_POSTGRES_DSN"), os.Getenv("APP_TEST_REDIS_ADDR")
		if dsn == "" || redisAddr == "" {
			t.Skip("set APP_TEST_POSTGRES_DSN and APP_TEST_REDIS_ADDR for the HTTP process integration")
		}
		pg, err := pgx.ParseConfig(dsn)
		require.NoError(t, err)
		host, redisPort, err := net.SplitHostPort(redisAddr)
		require.NoError(t, err)
		env = append(
			env,
			"SERVER_HTTP_ENABLED=true",
			"MQ_ENABLED=true",
			"MQ_DRIVER=memory",
			"DATABASE_ENABLED=true",
			"MAIN_DB_HOST="+pg.Host,
			"MAIN_DB_PORT="+strconv.Itoa(int(pg.Port)),
			"MAIN_DB_USERNAME="+pg.User,
			"MAIN_DB_PASSWORD="+pg.Password,
			"MAIN_DB_DATABASE="+pg.Database,
			"REDIS_ENABLED=true",
			"CACHE_REDIS_HOST="+host,
			"CACHE_REDIS_PORT="+redisPort,
			"STORAGE_ENABLED=true",
		)
	}
	return env
}

func appProcessReady(scenario, dir, address string) bool {
	switch scenario {
	case "memory consumer":
		logs, _ := os.ReadFile(filepath.Join(dir, "var", "logs", "process.log"))
		return strings.Contains(string(logs), "Event consumer service started successfully")
	case "health":
		client := &http.Client{Timeout: 200 * time.Millisecond}
		for _, path := range []string{"/startupz", "/livez", "/readyz", "/health", "/healthz"} {
			resp, err := client.Get("http://" + address + path)
			if err != nil {
				return false
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return false
			}
		}
		return true
	default:
		client := &http.Client{Timeout: time.Second}
		// An invalid login reaches the real Passport route without requiring a database row.
		resp, err := client.Post(
			"http://"+address+"/v1/passport/login",
			"application/json",
			strings.NewReader("{}"),
		)
		if err != nil {
			return false
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		return err == nil && resp.StatusCode == http.StatusOK && strings.Contains(string(body), `"code":0`)
	}
}

// All external endpoints initially point at one connection counter. Each positive
// integration overrides only the startup dependencies it expects to use.
const processConfig = `
app: {name: process, environment: test}
config_center: {type: static, etcd: {endpoints: ["%[1]s"], key: /app/config}}
server:
  health: {enabled: false, port: 0}
  http: {enabled: false, host: 127.0.0.1, port: 0}
  grpc: {enabled: false}
  websocket: {enabled: false}
  event: {enabled: false, driver: mq}
database: {enabled: false, migration: {enabled: false}, driver: postgres, host: 127.0.0.1, port: %[2]d, username: ignored, password: ignored, database: ignored}
redis:
  enabled: false
  main: &redis {mode: standalone, host: 127.0.0.1, port: "%[2]d"}
  cache: *redis
  mq: *redis
cache: {driver: memory}
storage: {enabled: false, driver: local, local: {root_path: uploads, multipart_storage: file}}
message_queue: {enabled: false, driver: amqp, amqp: {host: 127.0.0.1, port: "%[2]d"}}
etcd: {grpc: {enabled: false, addr: "%[1]s"}}
gateway: {enabled: false, type: etcd, etcd: {endpoints: ["%[1]s"]}}
monitor:
  enabled: false
  tracer: &otlp {otlp_enabled: true, otlp_endpoint: "http://%[1]s", otlp_interval: 10ms}
  log: *otlp
  metrics: *otlp
`

package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultReadinessCheckTimeout = 2 * time.Second
	maxDrainRequestBodyBytes     = 4096
)

var (
	probeJSONReady    = []byte(`{"status":"ready"}` + "\n")
	probeJSONStarting = []byte(`{"status":"starting","detail":"starting"}` + "\n")
	probeJSONDraining = []byte(`{"status":"draining","detail":"not ready"}` + "\n")
	probeJSONStopping = []byte(`{"status":"stopping","detail":"not ready"}` + "\n")
	probeJSONStopped  = []byte(`{"status":"stopped","detail":"not ready"}` + "\n")
)

type probeResponse struct {
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// ReadinessChecker 就绪检查回调；返回 nil 表示该检查项通过。
type ReadinessChecker func(ctx context.Context) error

// ProbeServer 提供标准 Kubernetes 探针与本机主动摘流管理接口：
//   - GET/HEAD /startupz : 非 Starting 状态即返回 200
//   - GET/HEAD /livez    : 进程存活即返回 200（不因依赖抖动或 Draining 失败）
//   - GET/HEAD /readyz   : 仅 Ready 状态且所有 ReadinessChecker 通过返回 200
//   - GET/HEAD /health   : /readyz 别名，兼容既有监控探针
//   - GET/HEAD /healthz  : /readyz 别名，兼容常用健康检查路径
//   - POST     /-/drain  : 仅允许 loopback 访问，供 K8s preStop 提前触发摘流
type ProbeServer struct {
	addr         string
	state        atomic.Int32
	checkers     []ReadinessChecker
	checkTimeout time.Duration

	mu         sync.RWMutex
	onDrain    func()
	httpServer *http.Server
	boundAddr  string
}

// NewProbeServer 创建探针 HTTP 服务，初始状态为 StateStarting。
func NewProbeServer(addr string, onDrain func(), checkers ...ReadinessChecker) *ProbeServer {
	ps := &ProbeServer{
		addr:         addr,
		checkers:     append([]ReadinessChecker(nil), checkers...),
		checkTimeout: defaultReadinessCheckTimeout,
		onDrain:      onDrain,
	}
	ps.state.Store(int32(StateStarting))
	return ps
}

// SetOnDrain 设置或更新 /-/drain 回调，允许探针先由 DI 构造后再挂载到 Manager。
func (ps *ProbeServer) SetOnDrain(fn func()) {
	ps.mu.Lock()
	ps.onDrain = fn
	ps.mu.Unlock()
}

// SetState 原子更新生命周期状态。
func (ps *ProbeServer) SetState(s State) {
	ps.state.Store(int32(s))
}

// CompareAndSwapState 仅当当前状态等于 old 时原子切换为 next，防止并发状态回退。
func (ps *ProbeServer) CompareAndSwapState(old, next State) bool {
	return ps.state.CompareAndSwap(int32(old), int32(next))
}

// State 读取当前生命周期状态。
func (ps *ProbeServer) State() State {
	return State(ps.state.Load())
}

// Addr 返回实际监听地址（适用于 addr 为 ":0" 的动态端口场景）。
func (ps *ProbeServer) Addr() string {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	if ps.boundAddr != "" {
		return ps.boundAddr
	}
	return ps.addr
}

// Start 同步绑定端口并在后台提供探针 HTTP 服务（幂等，重复调用不会泄漏监听端口）。
func (ps *ProbeServer) Start() error {
	ps.mu.Lock()
	if ps.httpServer != nil {
		ps.mu.Unlock()
		return nil
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/startupz", ps.handleStartup)
	mux.HandleFunc("/livez", ps.handleLive)
	mux.HandleFunc("/readyz", ps.handleReady)
	mux.HandleFunc("/health", ps.handleReady)
	mux.HandleFunc("/healthz", ps.handleReady)
	mux.HandleFunc("/-/drain", ps.handleDrain)

	ln, err := net.Listen("tcp", ps.addr)
	if err != nil {
		ps.mu.Unlock()
		return err
	}

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    1 << 16, // 64 KiB
	}
	ps.boundAddr = ln.Addr().String()
	ps.httpServer = srv
	ps.mu.Unlock()

	go func() {
		if serveErr := srv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			slog.Error("lifecycle: probe server exited unexpectedly", "addr", ps.Addr(), "error", serveErr)
		}
	}()
	return nil
}

// Shutdown 优雅关闭探针 HTTP 服务（幂等）；超时后兜底强制关闭监听器。
func (ps *ProbeServer) Shutdown(ctx context.Context) error {
	ps.mu.Lock()
	srv := ps.httpServer
	ps.httpServer = nil
	ps.mu.Unlock()
	if srv == nil {
		return nil
	}
	if err := srv.Shutdown(ctx); err != nil {
		return errors.Join(err, srv.Close())
	}
	return nil
}

func (ps *ProbeServer) handleStartup(w http.ResponseWriter, r *http.Request) {
	if !allowProbeReadMethod(w, r) {
		return
	}
	st := ps.State()
	if st == StateStarting {
		writeProbeBytes(w, r, http.StatusServiceUnavailable, probeJSONStarting)
		return
	}
	writeProbeJSON(w, r, http.StatusOK, st.String(), "")
}

func (ps *ProbeServer) handleLive(w http.ResponseWriter, r *http.Request) {
	if !allowProbeReadMethod(w, r) {
		return
	}
	st := ps.State()
	if st == StateReady {
		writeProbeBytes(w, r, http.StatusOK, probeJSONReady)
		return
	}
	writeProbeJSON(w, r, http.StatusOK, st.String(), "")
}

func (ps *ProbeServer) handleReady(w http.ResponseWriter, r *http.Request) {
	if !allowProbeReadMethod(w, r) {
		return
	}
	st := ps.State()
	if st != StateReady {
		switch st {
		case StateStarting:
			writeProbeBytes(w, r, http.StatusServiceUnavailable, probeJSONStarting)
		case StateDraining:
			writeProbeBytes(w, r, http.StatusServiceUnavailable, probeJSONDraining)
		case StateStopping:
			writeProbeBytes(w, r, http.StatusServiceUnavailable, probeJSONStopping)
		case StateStopped:
			writeProbeBytes(w, r, http.StatusServiceUnavailable, probeJSONStopped)
		default:
			writeProbeJSON(w, r, http.StatusServiceUnavailable, st.String(), "not ready")
		}
		return
	}

	if len(ps.checkers) > 0 {
		checkCtx, cancel := context.WithTimeout(r.Context(), ps.checkTimeout)
		defer cancel()
		for i, check := range ps.checkers {
			if check == nil {
				continue
			}
			if err := check(checkCtx); err != nil {
				// 仅在服务端日志输出具体错误，响应体不透传底层敏感信息（如 DSN/内网地址）。
				slog.Warn("lifecycle: readiness check failed", "checker_index", i, "error", err)
				writeProbeJSON(w, r, http.StatusServiceUnavailable, st.String(), "check failed")
				return
			}
		}
	}

	writeProbeBytes(w, r, http.StatusOK, probeJSONReady)
}

func (ps *ProbeServer) handleDrain(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if r.Body != nil {
		_, _ = io.Copy(io.Discard, http.MaxBytesReader(w, r.Body, maxDrainRequestBodyBytes))
	}
	ps.mu.RLock()
	onDrain := ps.onDrain
	ps.mu.RUnlock()
	if onDrain != nil {
		onDrain()
	}
	writeProbeJSON(w, r, http.StatusOK, ps.State().String(), "draining triggered")
}

func allowProbeReadMethod(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	w.Header().Set("Allow", "GET, HEAD")
	w.WriteHeader(http.StatusMethodNotAllowed)
	return false
}

func writeProbeBytes(w http.ResponseWriter, r *http.Request, code int, body []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

func writeProbeJSON(w http.ResponseWriter, r *http.Request, code int, status, detail string) {
	body, err := json.Marshal(probeResponse{
		Status: status,
		Detail: detail,
	})
	if err != nil {
		writeProbeBytes(w, r, code, []byte(`{"status":"unknown"}`+"\n"))
		return
	}
	body = append(body, '\n')
	writeProbeBytes(w, r, code, body)
}

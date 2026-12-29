package lifecycle

// State 表示服务进程的生命周期状态。
type State int32

const (
	// StateStarting 启动初始化中：依赖初始化与端口监听尚未完成。
	StateStarting State = iota
	// StateReady 就绪：已绑定监听端口并可接收新流量。
	StateReady
	// StateDraining 摘流中：/readyz 返回 503，已向注册中心摘流，等待路由传播期间仍处理尾包。
	StateDraining
	// StateStopping 排空中：停止接收新请求，正在排空在途 HTTP/gRPC/流式任务与后台协程。
	StateStopping
	// StateStopped 已停止：所有资源释放完成。
	StateStopped
)

// String 返回状态的可读名称。
func (s State) String() string {
	switch s {
	case StateStarting:
		return "starting"
	case StateReady:
		return "ready"
	case StateDraining:
		return "draining"
	case StateStopping:
		return "stopping"
	case StateStopped:
		return "stopped"
	default:
		return "unknown"
	}
}

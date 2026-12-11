package health

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/goairix/app/internal/infrastructure/config"
)

const healthWriteTimeout = 2 * time.Second

// Server 容器环境健康检查服务
type Server struct {
	config   *config.Config
	mu       sync.Mutex
	listener net.Listener
	wg       sync.WaitGroup
}

func NewServer(cfg *config.Config) *Server {
	return &Server{
		config: cfg,
	}
}

func (s *Server) IsEnabled() bool {
	return s.config.Server.Health.Enabled
}

func (s *Server) Name() string {
	return "Health"
}

func (s *Server) Addr() string {
	return fmt.Sprintf("127.0.0.1:%d", s.config.Server.Health.Port)
}

func (s *Server) Start() error {
	listener, err := net.Listen("tcp4", fmt.Sprintf(":%d", s.config.Server.Health.Port))
	if err != nil {
		return err
	}

	s.mu.Lock()
	s.listener = listener
	s.mu.Unlock()

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() { _ = listener.Close() }()
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				if errors.Is(acceptErr, net.ErrClosed) {
					return
				}
				// 瞬时错误（如 FD 紧张）短暂退避后继续，避免退出循环却保留未关闭端口。
				time.Sleep(50 * time.Millisecond)
				continue
			}
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				s.health(conn)
			}()
		}
	}()

	return nil
}

func (s *Server) Stop(ctx context.Context) error {
	s.mu.Lock()
	listener := s.listener
	s.mu.Unlock()
	if listener == nil {
		return nil
	}
	err := listener.Close()
	if errors.Is(err, net.ErrClosed) {
		err = nil
	}
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return err
	case <-ctx.Done():
		return errors.Join(err, ctx.Err())
	}
}

func (s *Server) health(conn net.Conn) {
	defer func() {
		_ = conn.Close()
	}()
	_ = conn.SetWriteDeadline(time.Now().Add(healthWriteTimeout))
	_, _ = conn.Write([]byte("running"))
}

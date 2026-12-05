package provider

import (
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/goairix/rpc"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/resolver/manual"

	"github.com/goairix/app/internal/infrastructure/config"
)

type discoverFunc func(name string, opts ...rpc.ServiceDiscoveryOption) (*grpc.ClientConn, error)

func (f discoverFunc) ServiceConn(name string, opts ...rpc.ServiceDiscoveryOption) (*grpc.ClientConn, error) {
	return f(name, opts...)
}

type closeFunc func() error

func (f closeFunc) Close() error { return f() }

func TestOutboundDiscoveryOwnership(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("fail=%t", fail), func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Etcd.GRPC.Addr = "127.0.0.1:2379"
			cfg.GRPCClient.Targets = map[string]config.GRPCTarget{}
			for _, name := range []string{"one", "two", "broken"} {
				cfg.GRPCClient.Targets[name] = config.GRPCTarget{
					Mode:        "discovery",
					ServiceName: name,
				}
			}
			var builds, closes int
			var opened []*grpc.ClientConn
			closed := make(chan string, 4)
			fault := errors.New("dial failed")
			discovery := func(*config.Config) (rpc.ServiceDiscovery, io.Closer, error) {
				builds++
				dial := func(
					name string,
					opts ...rpc.ServiceDiscoveryOption,
				) (*grpc.ClientConn, error) {
					if name == "broken" {
						return nil, fault
					}
					b := manual.NewBuilderWithScheme("test")
					b.CloseCallback = func() { closed <- name }
					conn, err := rpc.NewServiceDiscovery(b).ServiceConn(name, opts...)
					require.NoError(t, err)
					conn.Connect()
					opened = append(opened, conn)
					return conn, nil
				}
				closeBackend := func() error {
					closes++
					closed <- "backend"
					return nil
				}
				return discoverFunc(dial), closeFunc(closeBackend), nil
			}
			empty, err := newGRPCClients(cfg, nil, discovery)
			require.NoError(t, err)
			require.NoError(t, empty.Close())
			require.Zero(t, builds)
			names := []string{"one", "one", "two"}
			if fail {
				names = append(names, "broken")
			}
			clients, err := newGRPCClients(cfg, names, discovery)
			if fail {
				require.ErrorIs(t, err, fault)
				require.Nil(t, clients)
			} else {
				require.NoError(t, err)
				require.Equal(t, opened[0], clients.Conn("one"))
				require.NoError(t, clients.Close())
				require.NoError(t, clients.Close())
			}
			require.Len(t, opened, 2)
			require.Equal(t, 1, builds)
			require.Equal(t, 1, closes)
			require.Len(t, closed, 3)
			require.ElementsMatch(
				t,
				[]string{"one", "two"},
				[]string{<-closed, <-closed},
			)
			require.Equal(t, "backend", <-closed)
		})
	}
}

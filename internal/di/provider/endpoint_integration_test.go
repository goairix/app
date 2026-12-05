package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/goairix/rpc/metadata"
	"github.com/stretchr/testify/require"
	pb "go.etcd.io/etcd/api/v3/etcdserverpb"
	clientv3 "go.etcd.io/etcd/client/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	commonv1 "github.com/goairix/app/api/generated/go/proto/common/v1"
	filev1 "github.com/goairix/app/api/generated/go/proto/file/v1"
	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/server"
	"github.com/goairix/app/internal/interfaces/grpc/service"
)

// Bound listeners enter Accept before their addresses reach the publication provider.
func serveTestEndpoint(t *testing.T, host string, serve func(net.Listener) error) string {
	t.Helper()
	l, err := server.ListenTCP(net.JoinHostPort(host, "0"))
	if err != nil && strings.Contains(host, ":") {
		t.Skipf("IPv6 listener unavailable: %v", err)
	}
	require.NoError(t, err)
	process := server.Serve(l, serve)
	select {
	case <-process.Ready:
	case <-process.Done:
		t.Fatalf("Serve exited before Accept: %v", process.Err())
	case <-time.After(2 * time.Second):
		t.Fatal("Serve never entered Accept")
	}
	return l.Addr().String()
}

func checkPublishedAddr(t *testing.T, host, bound, advertised string) {
	t.Helper()
	actual, err := netip.ParseAddrPort(bound)
	require.NoError(t, err)
	address, err := netip.ParseAddrPort(advertised)
	require.NoError(t, err)
	require.Equal(
		t,
		actual.Port(),
		address.Port(),
		"publication lost the ephemeral port",
	)
	require.Equal(t, netip.MustParseAddr(host).Is4(), address.Addr().Is4())
	if actual.Addr().IsUnspecified() {
		require.False(t, address.Addr().IsUnspecified())
		require.False(t, address.Addr().IsLoopback())
	} else {
		require.Equal(t, actual.Addr(), address.Addr())
	}
}

func readEndpointHTTP(t *testing.T, ctx context.Context, addr string) {
	t.Helper()
	location := url.URL{
		Scheme: "http",
		Host:   addr,
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location.String(), nil)
	require.NoError(t, err)
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	resp, err := (&http.Client{Transport: transport}).Do(req)
	require.NoError(t, err)
	defer func() { require.NoError(t, resp.Body.Close()) }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "file-app", string(body))
}

func grpcTestConn(t *testing.T, target string, opts ...grpc.DialOption) *grpc.ClientConn {
	t.Helper()
	opts = append(
		opts,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithNoProxy(),
	)
	conn, err := grpc.NewClient(target, opts...)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	return conn
}

func checkFileEndpoint(t *testing.T, ctx context.Context, conn *grpc.ClientConn) {
	t.Helper()
	out, err := filev1.NewFileServiceClient(conn).Metadata(
		ctx,
		&commonv1.MetadataRequest{},
		grpc.WaitForReady(true),
	)
	require.NoError(t, err)
	require.Equal(t, "file.FileService", out.GetMetadata().GetServiceName())
}

// Each enabled protocol must publish even when the other protocol is disabled.
func TestGatewayAndGRPCRegistrationSwitches(t *testing.T) {
	endpoint := os.Getenv("CONFIG_TEST_ETCD_ENDPOINT")
	if endpoint == "" {
		t.Skip("requires CONFIG_TEST_ETCD_ENDPOINT")
	}
	observer, err := clientv3.New(clientv3.Config{
		Endpoints:   []string{endpoint},
		DialTimeout: time.Second,
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, observer.Close()) })

	for _, tc := range []struct {
		name          string
		gateway, grpc bool
		wantKeyPrefix string
	}{
		{
			"gateway off",
			false,
			true,
			"/grpc/file.FileService/",
		},
		{
			"gRPC server off",
			true,
			false,
			"/http/orders/",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			prefix := fmt.Sprintf("/app-switch-test/%d", time.Now().UnixNano())
			cfg := &config.Config{App: config.AppConfig{Name: "orders"}}
			cfg.Server.HTTP.Enabled = true
			cfg.Server.GRPC.Enabled = tc.grpc
			cfg.Gateway = config.Gateway{
				Enabled: tc.gateway,
				Type:    "etcd",
				Etcd: config.GatewayEtcd{
					Endpoints: []string{endpoint},
					Prefix:    prefix + "/http",
				},
			}
			cfg.Etcd.GRPC.Addr, cfg.Etcd.GRPC.KeyPrefix = endpoint, prefix+"/grpc"
			enabled := true
			cfg.Etcd.GRPC.Enabled = &enabled

			p, err := NewPublications(ctx, cfg)
			require.NoError(t, err)
			defer func() { require.NoError(t, p.Withdraw(ctx)) }()
			require.Equal(t, tc.gateway, p.http != nil)
			require.Equal(t, tc.grpc, p.grpc != nil)
			require.NoError(t, p.PublishHTTP(ctx, "127.0.0.1:8080"))
			err = p.PublishGRPC(
				ctx,
				"127.0.0.1:3000",
				[]metadata.ServiceRegisterMetadata{{ServiceName: "file.FileService"}},
				nil,
			)
			require.NoError(t, err)
			records, err := observer.Get(
				ctx,
				prefix+"/",
				clientv3.WithPrefix(),
				clientv3.WithKeysOnly(),
			)
			require.NoError(t, err)
			require.Len(t, records.Kvs, 1)
			require.True(
				t,
				strings.HasPrefix(string(records.Kvs[0].Key), prefix+tc.wantKeyPrefix),
				"unexpected key: %s",
				records.Kvs[0].Key,
			)
		})
	}
}

// Set CONFIG_TEST_ETCD_ENDPOINT to a disposable etcd cluster to exercise both legacy encodings.
func TestPublishedEndpointsServeFromAdvertisedAddresses(t *testing.T) {
	endpoint := os.Getenv("CONFIG_TEST_ETCD_ENDPOINT")
	if endpoint == "" {
		t.Skip("requires CONFIG_TEST_ETCD_ENDPOINT")
	}
	for _, host := range []string{"127.0.0.1", "0.0.0.0", "::1", "::"} {
		t.Run(host, func(t *testing.T) {
			if host == "::" {
				candidates, err := net.InterfaceAddrs()
				require.NoError(t, err)
				var usable bool
				for _, candidate := range candidates {
					p, err := netip.ParsePrefix(candidate.String())
					if err == nil && p.Addr().Is6() && p.Addr().IsGlobalUnicast() {
						usable = true
						break
					}
				}
				if !usable {
					t.Skip("no routable IPv6 address for wildcard listener")
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			prefix := fmt.Sprintf("/app-endpoint-test/%d", time.Now().UnixNano())
			cfg := &config.Config{
				App: config.AppConfig{
					Name:        "file-app",
					Version:     "v2",
					Environment: "test",
				},
			}
			cfg.Server.HTTP.Host = host
			cfg.Server.GRPC.Host = host
			cfg.Server.HTTP.Enabled = true
			cfg.Server.GRPC.Enabled = true
			cfg.Gateway = config.Gateway{
				Enabled: true,
				Type:    "etcd",
				Etcd: config.GatewayEtcd{
					Endpoints: []string{endpoint},
					Prefix:    prefix + "/http",
				},
			}
			cfg.Etcd.GRPC.Addr = endpoint
			cfg.Etcd.GRPC.KeyPrefix = prefix + "/grpc"
			previous := config.Current()
			config.Publish(cfg)
			defer config.Publish(previous)

			hs := &http.Server{
				Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, _ = io.WriteString(w, "file-app")
				}),
				ReadHeaderTimeout: time.Second,
			}
			httpBound := serveTestEndpoint(t, host, hs.Serve)
			defer func() { require.NoError(t, hs.Close()) }()
			gs := grpc.NewServer()
			defer gs.Stop()
			file := service.NewFileService(nil)
			filev1.RegisterFileServiceServer(gs, file)
			healthpb.RegisterHealthServer(gs, health.NewServer())
			grpcBound := serveTestEndpoint(t, host, gs.Serve)
			services := []metadata.ServiceRegisterMetadata{
				file.RegisterMetadata(),
				{
					ServiceName: "grpc.health.v1.Health",
					Version:     "health-v1",
				},
			}
			p, err := NewPublications(ctx, cfg)
			require.NoError(t, err)
			t.Cleanup(func() {
				c, done := context.WithTimeout(context.Background(), time.Second*3)
				defer done()
				require.NoError(t, p.Withdraw(c))
			})
			require.NoError(t, p.PublishHTTP(ctx, httpBound))
			changes := make(chan metadata.ServiceMetadata, 8)
			err = p.PublishGRPC(
				ctx,
				grpcBound,
				services,
				func(m metadata.ServiceMetadata) { changes <- m },
			)
			require.NoError(t, err)

			observer, err := clientv3.New(clientv3.Config{
				Endpoints:   []string{endpoint},
				DialTimeout: time.Second,
			})
			require.NoError(t, err)
			defer func() { require.NoError(t, observer.Close()) }()
			entries, err := observer.Get(ctx, prefix+"/", clientv3.WithPrefix())
			require.NoError(t, err)
			require.Len(t, entries.Kvs, 3)
			var httpAddr, grpcAddr, fileKey string
			var fileState metadata.ServiceMetadata
			for _, kv := range entries.Kvs {
				require.NotZero(t, kv.Lease)
				key := string(kv.Key)
				if strings.HasPrefix(key, prefix+"/http/file-app/") {
					var record struct {
						Host    string
						Port    int
						Version string
						ID      string
					}
					require.NoError(t, json.Unmarshal(kv.Value, &record))
					require.Equal(t, "v2", record.Version)
					require.NotEmpty(t, record.ID)
					require.Equal(t, prefix+"/http/file-app/"+record.ID, key)
					httpAddr = fmt.Sprintf("%s:%d", record.Host, record.Port)
					checkPublishedAddr(t, host, httpBound, httpAddr)
				} else {
					var m metadata.ServiceMetadata
					require.NoError(t, m.Unmarshal(kv.Value))
					require.Equal(t, prefix+"/grpc/"+m.ServiceName+"/"+m.InstanceID, key)
					require.NotEmpty(t, m.InstanceID)
					checkPublishedAddr(t, host, grpcBound, m.Address)
					switch m.ServiceName {
					case "file.FileService":
						fileKey, fileState = key, m
						require.Equal(t, file.RegisterMetadata().Tags, m.Tags)
					case "grpc.health.v1.Health":
						require.Equal(t, "health-v1", m.Version)
					default:
						t.Fatalf("unexpected discovery name %q", m.ServiceName)
					}
					grpcAddr = m.Address
				}
			}
			require.NotEmpty(t, fileKey)
			readEndpointHTTP(t, ctx, httpAddr)

			// A pure client only creates its resolver. Both server publications stay disabled.
			clientCfg := *cfg
			off := false
			clientCfg.App.Name = "discovery-only"
			clientCfg.Etcd.GRPC.Enabled = &off
			clientCfg.Gateway.Enabled = false
			clientPubs, err := NewPublications(ctx, &clientCfg)
			require.NoError(t, err)
			require.NoError(t, clientPubs.PublishHTTP(ctx, httpBound))
			require.NoError(t, clientPubs.PublishGRPC(ctx, grpcBound, services, nil))
			builder, closer, err := NewGRPCDiscovery(&clientCfg)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, closer.Close()) })
			direct := grpcTestConn(
				t,
				builder.Scheme()+":///file.FileService",
				grpc.WithResolvers(builder),
			)
			checkFileEndpoint(t, ctx, direct)
			healthConn := grpcTestConn(
				t,
				builder.Scheme()+":///grpc.health.v1.Health",
				grpc.WithResolvers(builder),
			)
			check, err := healthpb.NewHealthClient(healthConn).Check(
				ctx,
				&healthpb.HealthCheckRequest{},
				grpc.WaitForReady(true),
			)
			require.NoError(t, err)
			require.Equal(t, healthpb.HealthCheckResponse_SERVING, check.Status)
			entries, err = observer.Get(ctx, prefix+"/", clientv3.WithPrefix())
			require.NoError(t, err)
			require.Len(t, entries.Kvs, 3, "discovery-only client must not publish")
			require.NoError(t, clientPubs.Withdraw(ctx))

			fileState.Status, fileState.Weight = metadata.ServiceStatusDown, 17
			_, err = observer.Put(ctx, fileKey, fileState.String(), clientv3.WithIgnoreLease())
			require.NoError(t, err)
			select {
			case observed := <-changes:
				require.Equal(t, fileState.InstanceID, observed.InstanceID)
				require.Equal(t, fileState.Status, observed.Status)
				require.Equal(t, fileState.Weight, observed.Weight)
			case <-ctx.Done():
				t.Fatal("no app status callback")
			}
			require.NoError(t, p.Withdraw(ctx))
			entries, err = observer.Get(ctx, prefix+"/", clientv3.WithPrefix())
			require.NoError(t, err)
			require.Empty(t, entries.Kvs)

			// A listening socket without an etcd server records any accidental registry dial.
			probe, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			require.NoError(t, err)
			defer func() { require.NoError(t, probe.Close()) }()
			clientCfg.Etcd.GRPC.Addr = probe.Addr().String()
			clientCfg.Gateway.Etcd.Endpoints = []string{probe.Addr().String()}
			fixed, err := NewPublications(ctx, &clientCfg)
			require.NoError(t, err)
			require.NoError(t, fixed.PublishHTTP(ctx, httpBound))
			require.NoError(t, fixed.PublishGRPC(ctx, grpcBound, services, nil))
			readEndpointHTTP(t, ctx, httpAddr)
			checkFileEndpoint(t, ctx, grpcTestConn(t, "passthrough:///"+grpcAddr))
			require.NoError(t, fixed.Withdraw(ctx))
			require.NoError(t, probe.SetDeadline(time.Now().Add(75*time.Millisecond)))
			unexpected, dialErr := probe.Accept()
			if unexpected != nil {
				_ = unexpected.Close()
				t.Fatal("fixed-address setup dialed registry")
			}
			require.ErrorIs(t, dialErr, os.ErrDeadlineExceeded)
		})
	}
}

// The same cluster can be configured through different endpoint strings in legacy deployments.
func TestSharedEtcdClusterRejectsOverlappingPublicationPrefixes(t *testing.T) {
	endpoint := os.Getenv("CONFIG_TEST_ETCD_ENDPOINT")
	if endpoint == "" {
		t.Skip("requires CONFIG_TEST_ETCD_ENDPOINT")
	}
	// Both forms are accepted by the etcd client. Comparing endpoint strings would miss this case.
	if !strings.Contains(endpoint, "://") {
		endpoint = "http://" + endpoint
	}
	location, err := url.Parse(endpoint)
	require.NoError(t, err)
	if location.Scheme != "http" {
		t.Skip("alternate plaintext authority requires an HTTP fixture")
	}
	cfg := &config.Config{}
	cfg.Gateway = config.Gateway{
		Enabled: true,
		Type:    "etcd",
		Etcd: config.GatewayEtcd{
			Endpoints: []string{endpoint},
			Prefix:    "/shared",
		},
	}
	cfg.Server.HTTP.Enabled = true
	cfg.Server.GRPC.Enabled = true
	cfg.Etcd.GRPC.Addr = location.Host
	for _, prefix := range []string{"shared/", "/shared/grpc/"} {
		cfg.Etcd.GRPC.KeyPrefix = prefix
		p, err := NewPublications(t.Context(), cfg)
		if p != nil {
			require.NoError(t, p.Withdraw(t.Context()))
		}
		require.ErrorContains(t, err, "overlaps")
	}
}

// This etcd proxy forwards real leases and commits. For the second gRPC service it
// withholds the transaction response on the network until the publishing context exits.
type lostReplyProxy struct {
	pb.UnimplementedKVServer
	pb.UnimplementedLeaseServer
	kv        pb.KVClient
	lease     pb.LeaseClient
	blocked   string
	committed chan struct{}
}

func (p *lostReplyProxy) LeaseGrant(ctx context.Context, r *pb.LeaseGrantRequest) (*pb.LeaseGrantResponse, error) {
	return p.lease.LeaseGrant(ctx, r)
}

func (p *lostReplyProxy) LeaseRevoke(ctx context.Context, r *pb.LeaseRevokeRequest) (*pb.LeaseRevokeResponse, error) {
	return p.lease.LeaseRevoke(ctx, r)
}

func (p *lostReplyProxy) Txn(ctx context.Context, r *pb.TxnRequest) (*pb.TxnResponse, error) {
	resp, err := p.kv.Txn(ctx, r)
	if err != nil || !resp.Succeeded {
		return resp, err
	}
	for _, op := range r.Success {
		if put := op.GetRequestPut(); put != nil && strings.HasPrefix(string(put.Key), p.blocked) {
			close(p.committed)
			<-ctx.Done()
			return nil, ctx.Err()
		}
	}
	return resp, nil
}

func TestPartialGRPCPublicationRollsBackHTTPAndGRPCLeases(t *testing.T) {
	ep := os.Getenv("CONFIG_TEST_ETCD_ENDPOINT")
	if ep == "" {
		t.Skip("requires CONFIG_TEST_ETCD_ENDPOINT")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	prefix := fmt.Sprintf("/app-partial-publication/%d", time.Now().UnixNano())
	upstream, err := clientv3.New(clientv3.Config{
		Endpoints:   []string{ep},
		DialTimeout: time.Second,
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, upstream.Close()) })
	proxy := &lostReplyProxy{
		kv:        pb.NewKVClient(upstream.ActiveConnection()),
		lease:     pb.NewLeaseClient(upstream.ActiveConnection()),
		blocked:   prefix + "/grpc/blocked/",
		committed: make(chan struct{}),
	}
	gs := grpc.NewServer()
	pb.RegisterKVServer(gs, proxy)
	pb.RegisterLeaseServer(gs, proxy)
	addr := serveTestEndpoint(t, "127.0.0.1", gs.Serve)
	t.Cleanup(gs.Stop)

	cfg := &config.Config{}
	cfg.App.Name = "file-app"
	cfg.Server.HTTP.Enabled = true
	cfg.Server.GRPC.Enabled = true
	cfg.Gateway = config.Gateway{
		Enabled: true,
		Type:    "etcd",
		Etcd: config.GatewayEtcd{
			Endpoints: []string{ep},
			Prefix:    prefix + "/http",
		},
	}
	cfg.Etcd.GRPC.Addr = addr
	cfg.Etcd.GRPC.KeyPrefix = prefix + "/grpc"
	p, err := NewPublications(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 3*time.Second)
		defer done()
		require.NoError(t, p.Withdraw(cleanup))
	})
	require.NoError(t, p.PublishHTTP(ctx, "127.0.0.1:8080"))
	publication, stop := context.WithCancel(ctx)
	result := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		result <- p.PublishGRPC(
			publication,
			"127.0.0.1:9090",
			[]metadata.ServiceRegisterMetadata{{ServiceName: "file.FileService"}, {ServiceName: "blocked"}},
			nil,
		)
	}()
	defer func() {
		stop()
		<-finished
	}()
	select {
	case <-proxy.committed:
	case err := <-result:
		t.Fatalf("PublishGRPC returned before the blocked write: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	list := func() int64 {
		t.Helper()
		rsp, err := upstream.Get(
			ctx,
			prefix+"/",
			clientv3.WithPrefix(),
			clientv3.WithCountOnly(),
		)
		require.NoError(t, err)
		return rsp.Count
	}
	require.EqualValues(
		t,
		3,
		list(),
		"all writes have committed while the final acknowledgement is held",
	)
	stop()
	require.ErrorIs(t, <-result, context.Canceled)
	require.EqualValues(
		t,
		2,
		list(),
		"failed registration must revoke its unacknowledged write",
	)
	require.NoError(t, p.Withdraw(ctx))
	require.Zero(
		t,
		list(),
		"rollback must remove the earlier HTTP and gRPC publications",
	)
}

package provider

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/goairix/gateway/sdk/etcd"

	"github.com/goairix/app/internal/infrastructure/config"
)

func TestGatewayRegistrationSkipped(t *testing.T) {
	for _, cfg := range []*config.Config{
		{Server: config.Server{HTTP: config.HTTPConfig{Enabled: true}}},
		{Gateway: config.Gateway{Enabled: true}},
	} {
		reg, err := NewPublications(t.Context(), cfg)
		if err != nil || reg.http != nil {
			t.Fatalf("disabled registration = (%v, %v)", reg, err)
		}
	}
}

func TestGatewayRegistrationFailure(t *testing.T) {
	cfg := &config.Config{
		App:    config.AppConfig{Name: "orders"},
		Server: config.Server{HTTP: config.HTTPConfig{Enabled: true}},
		Gateway: config.Gateway{
			Enabled: true,
			Type:    "etcd",
		},
	}
	if reg, err := NewPublications(t.Context(), cfg); reg != nil || err == nil {
		t.Fatal("accepted empty endpoints")
	}
	cfg.Gateway.Etcd.Endpoints = []string{"127.0.0.1:1"}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	pub, err := NewPublications(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pub.Withdraw(t.Context()) }()
	if err := pub.PublishHTTP(ctx, "127.0.0.1:8080"); err == nil {
		t.Fatal("canceled registration must fail")
	}
	cfg.Gateway.Type = "unknown"
	if reg, err := NewPublications(t.Context(), cfg); reg != nil || err == nil {
		t.Fatal("accepted unknown registry type")
	}
}

// Set CONFIG_TEST_ETCD_ENDPOINT to a disposable etcd to exercise the released SDK.
func TestGatewayEtcdLifecycle(t *testing.T) {
	endpoint := os.Getenv("CONFIG_TEST_ETCD_ENDPOINT")
	if endpoint == "" {
		t.Skip("set CONFIG_TEST_ETCD_ENDPOINT to run the etcd integration")
	}
	for _, tc := range []struct{ name, appVersion, wantVersion string }{
		{
			"explicit",
			"v2",
			"v2",
		},
		{
			"fallback",
			"",
			"v1",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prefix := fmt.Sprintf("/app-gateway-test/%d/", time.Now().UnixNano())
			cfg := &config.Config{
				App: config.AppConfig{
					Name:        "orders",
					Environment: "testing",
					Version:     tc.appVersion,
				},
				Monitor: config.Monitor{ServiceVersion: "v1"},
				Server:  config.Server{HTTP: config.HTTPConfig{Enabled: true}},
				Gateway: config.Gateway{
					Enabled: true,
					Type:    "etcd",
					Etcd: config.GatewayEtcd{
						Prefix:    prefix,
						Endpoints: []string{" , ", " " + endpoint + ", "},
					},
				},
			}
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			reg, err := NewPublications(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := reg.Withdraw(ctx); err != nil {
					t.Error(err)
				}
			}()
			if err := reg.PublishHTTP(ctx, "127.0.0.1:18765"); err != nil {
				t.Fatal(err)
			}
			observer, err := etcd.NewRegistry([]string{endpoint}, etcd.WithPrefix(prefix))
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := observer.Close(); err != nil {
					t.Error(err)
				}
			}()
			set, err := observer.GetInstances(ctx, cfg.App.Name)
			if err != nil {
				t.Fatal(err)
			}
			instances := set.All()
			if len(instances) != 1 {
				t.Fatalf("registered instances: %+v", instances)
			}
			got := instances[0]
			if got.Host != "127.0.0.1" || got.Port != 18765 || got.ID == "" ||
				got.Version != tc.wantVersion ||
				got.Metadata["protocol"] != "http" ||
				got.Metadata["env"] != "testing" {
				t.Fatalf("unexpected instance: %+v", got)
			}
			if err := reg.Withdraw(ctx); err != nil {
				t.Fatal(err)
			}
			for len(set.All()) != 0 {
				select {
				case <-ctx.Done():
					t.Fatal("instance still present after registry.Close")
				case <-time.After(10 * time.Millisecond):
				}
			}
		})
	}
}

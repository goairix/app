package config

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"
)

// Run against a disposable etcd endpoint with etcdctl on PATH.
func TestEtcdPublishesAppConfiguration(t *testing.T) {
	endpoint := os.Getenv("CONFIG_TEST_ETCD_ENDPOINT")
	if endpoint == "" {
		t.Skip("set CONFIG_TEST_ETCD_ENDPOINT to run etcd integration")
	}
	key := fmt.Sprintf("/goairix-app-test/%d/config", time.Now().UnixNano())
	command := func(args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		args = append([]string{"--endpoints", endpoint}, args...)
		if out, err := exec.CommandContext(ctx, "etcdctl", args...).CombinedOutput(); err != nil {
			t.Fatalf("etcdctl: %v: %s", err, out)
		}
	}
	t.Chdir(t.TempDir())
	t.Setenv("CONFIG_CENTER_TYPE", "etcd")
	t.Setenv("CONFIG_CENTER_ETCD_ENDPOINTS", endpoint)
	t.Setenv("CONFIG_CENTER_ETCD_KEY", key)
	t.Setenv("APP_NAME", "")
	t.Setenv("APP_ENV", "")
	if err := os.Unsetenv("APP_ENV"); err != nil {
		t.Fatal(err)
	}
	path := "config.yaml"
	if err := os.WriteFile(path, []byte("app: {name: local, environment: local}"), 0600); err != nil {
		t.Fatal(err)
	}
	command("put", key, "app: {name: remote, environment: first}")
	defer command("del", key)
	prev := Current()
	defer Publish(prev)
	r, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	}()
	if r.SourcePath != key || Current() != r.Config || r.Config.App.Name != "" ||
		r.Config.App.Environment != "first" {
		t.Fatal("initial remote merge or publication failed")
	}
	applied := make(chan struct{}, 1)
	if err := r.Watch(t.Context(), func(cfg *Config) {
		Publish(cfg)
		applied <- struct{}{}
	}); err != nil {
		t.Fatal(err)
	}
	command("put", key, "app: {name: updated}")
	select {
	case <-applied:
		if cfg := Current(); cfg.App.Name != "" || cfg.App.Environment != "local" {
			t.Fatalf("unexpected updated app config: %+v", cfg.App)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("app did not publish the updated snapshot")
	}
}

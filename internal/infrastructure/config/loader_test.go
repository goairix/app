package config

import (
	"os"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestLoadPublishesServiceConfiguration(t *testing.T) {
	prev := Current()
	t.Cleanup(func() { Publish(prev) })
	t.Chdir(t.TempDir())
	// godotenv fills missing variables in the process environment.
	t.Setenv("APP_ENV", "")
	if err := os.Unsetenv("APP_ENV"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APP_NAME", "")
	t.Setenv("STORAGE_DRIVER", "env-storage")
	t.Setenv("CONFIG_CENTER_TYPE", "static")
	t.Setenv("CONFIG_CENTER_ETCD_ENDPOINTS", "host1:2379,host2:2379")
	if err := os.WriteFile(".env", []byte("APP_ENV=dotenv-env\nAPP_NAME=ignored\n"), 0600); err != nil {
		t.Fatal(err)
	}
	const localConfig = `config_center:
  etcd: {key: service}
app: {name: local, environment: local, domain: local-domain}
`
	if err := os.WriteFile("config.yaml", []byte(localConfig), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig("config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if Current() != cfg || cfg.App.Name != "" || cfg.App.Environment != "dotenv-env" ||
		cfg.App.Domain != "local-domain" ||
		cfg.Storage.Driver != "env-storage" {
		t.Fatalf("incorrect service config: %+v, storage=%q", cfg.App, cfg.Storage.Driver)
	}
	if cc := cfg.ConfigCenter; cc == nil || cc.Type != "static" || cc.Etcd == nil || cc.Etcd.Key != "service" ||
		len(cc.Etcd.Endpoints) != 2 {
		t.Fatal("incorrect config center bootstrap")
	}
}

func TestGatewayConfig(t *testing.T) {
	for _, key := range []string{"GATEWAY_ENABLED", "GATEWAY_TYPE", "GATEWAY_ETCD_PREFIX"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	v := viper.New()
	// A standalone deployment can omit the gateway section entirely.
	cfg, err := decodeConfig(v)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Gateway.Enabled || cfg.Gateway.Type != "etcd" || cfg.Gateway.Etcd.Prefix != "/services/" {
		t.Fatalf("unexpected gateway defaults: %+v", cfg.Gateway)
	}
	t.Setenv("GATEWAY_ENABLED", "true")
	t.Setenv("GATEWAY_ETCD_ENDPOINTS", "first:2379,second:2379")
	t.Setenv("GATEWAY_ETCD_USERNAME", "test-user")
	t.Setenv("GATEWAY_ETCD_PASSWORD", "test-password")
	t.Setenv("APP_VERSION", "release")
	v.SetConfigType("yaml")
	const localConfig = `app: {version: local}
gateway: {type: etcd, etcd: {endpoints: [local:2379], prefix: /custom/}}`
	err = v.ReadConfig(strings.NewReader(localConfig))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err = decodeConfig(v)
	if err != nil {
		t.Fatal(err)
	}
	etcd := cfg.Gateway.Etcd
	if !cfg.Gateway.Enabled || cfg.App.Version != "release" || etcd.Prefix != "/custom/" ||
		etcd.Username != "test-user" ||
		etcd.Password != "test-password" ||
		strings.Join(etcd.Endpoints, ",") != "first:2379,second:2379" {
		t.Fatal("gateway YAML or environment override was not decoded")
	}
}

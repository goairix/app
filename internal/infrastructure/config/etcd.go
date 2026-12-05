package config

import (
	"github.com/spf13/viper"
)

type Etcd struct {
	GRPC etcdItem `mapstructure:"grpc"`
}

type etcdItem struct {
	Enabled   *bool  `mapstructure:"enabled"` // Nil follows the gRPC listener setting for older configurations.
	Addr      string `mapstructure:"addr"`
	KeyPrefix string `mapstructure:"key_prefix"`
	Username  string `mapstructure:"username"`
	Password  string `mapstructure:"password"`
	TLS       bool   `mapstructure:"tls"`
}

// PublishGRPC reports whether this process publishes its local gRPC listener.
func (cfg *Config) PublishGRPC() bool {
	enabled := cfg.Etcd.GRPC.Enabled
	return cfg.Server.GRPC.Enabled && (enabled == nil || *enabled)
}

func etcdBindEnv(d *viper.Viper) {
	_ = d.BindEnv("grpc.enabled", "GRPC_ETCD_ENABLED")
	_ = d.BindEnv("grpc.addr", "GRPC_ETCD_ADDR")
	_ = d.BindEnv("grpc.key_prefix", "GRPC_ETCD_PREFIX")
	_ = d.BindEnv("grpc.username", "GRPC_ETCD_USERNAME")
	_ = d.BindEnv("grpc.password", "GRPC_ETCD_PASSWORD")
	_ = d.BindEnv("grpc.tls", "GRPC_ETCD_TLS")
	d.SetDefault("grpc.addr", "127.0.0.1:2379")
}

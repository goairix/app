package config

import (
	"sync/atomic"

	etcdsource "github.com/goairix/config/source/etcd"
)

const (
	VarPath  string = "var"
	LogPath         = VarPath + "/logs"
	TempPath        = VarPath + "/tmp"
)

var currentConfig atomic.Pointer[Config]

// Current 返回最近一次发布的完整配置。调用方应在一次操作中复用同一个快照。
func Current() *Config {
	return currentConfig.Load()
}

// Publish 原子发布完整配置。发布后不得再修改 cfg 及其内部数据。
func Publish(cfg *Config) {
	currentConfig.Store(cfg)
}

type ConfigCenterConfig struct {
	Type string             `mapstructure:"type"`
	Etcd *etcdsource.Config `mapstructure:"etcd,omitempty"`
}

// Config 应用配置
type Config struct {
	ConfigCenter *ConfigCenterConfig `mapstructure:"config_center,omitempty"`
	App          AppConfig           `mapstructure:"app"`
	GRPCClient   GRPCClient          `mapstructure:"grpc_client"`
	Gateway      Gateway             `mapstructure:"gateway"`
	Server       Server              `mapstructure:"server"`
	Security     Security            `mapstructure:"security"`
	Database     DatabaseConfig      `mapstructure:"database"`
	Redis        Redis               `mapstructure:"redis"`
	Cache        Cache               `mapstructure:"cache"`
	MessageQueue MessageQueue        `mapstructure:"message_queue"`
	Etcd         Etcd                `mapstructure:"etcd"`
	Storage      Storage             `mapstructure:"storage"`
	File         FileConfig          `mapstructure:"file"`
	Monitor      Monitor             `mapstructure:"monitor"`
	ThirdParty   ThirdParty          `mapstructure:"third_party"`
}

// LoadConfig 加载配置（向后兼容）
func LoadConfig(configPath string) (*Config, error) {
	result, err := Load(configPath)
	if err != nil {
		return nil, err
	}
	return result.Config, result.Close()
}

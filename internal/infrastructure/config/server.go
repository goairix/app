package config

import "github.com/spf13/viper"

// Server 服务配置
type Server struct {
	HTTP      HTTPConfig      `mapstructure:"http"`
	GRPC      GRPCConfig      `mapstructure:"grpc"`
	WebSocket WebSocketConfig `mapstructure:"websocket"`
	Event     EventConfig     `mapstructure:"event"`
	Health    HealthConfig    `mapstructure:"health"`
}

// HTTPConfig HTTP服务配置
type HTTPConfig struct {
	Enabled bool   `mapstructure:"enabled"`
	Host    string `mapstructure:"host"`
	Port    int    `mapstructure:"port"`
}

// GRPCConfig gRPC配置
type GRPCConfig struct {
	Enabled bool   `mapstructure:"enabled"`
	Host    string `mapstructure:"host"`
	Port    int    `mapstructure:"port"`
}

// WebSocketConfig WebSocket配置
type WebSocketConfig struct {
	Enabled bool   `mapstructure:"enabled"`
	Host    string `mapstructure:"host"`
	Port    int    `mapstructure:"port"`
}

// EventConfig 事件消费者服务配置
type EventConfig struct {
	Enabled bool   `mapstructure:"enabled"`
	Driver  string `mapstructure:"driver"`
}

type HealthConfig struct {
	Enabled bool `mapstructure:"enabled"`
	Port    int  `mapstructure:"port"`
}

func serverBindEnv(v *viper.Viper) {
	_ = v.BindEnv("http.enabled", "SERVER_HTTP_ENABLED")
	_ = v.BindEnv("grpc.enabled", "SERVER_GRPC_ENABLED")
	_ = v.BindEnv("websocket.enabled", "SERVER_WEBSOCKET_ENABLED")
	_ = v.BindEnv("event.enabled", "SERVER_EVENT_ENABLED")
	_ = v.BindEnv("health.enabled", "SERVER_HEALTH_ENABLED")
	_ = v.BindEnv("http.port", "SERVER_HTTP_PORT")
	_ = v.BindEnv("grpc.port", "SERVER_GRPC_PORT")
	_ = v.BindEnv("websocket.port", "SERVER_WEBSOCKET_PORT")
	_ = v.BindEnv("health.port", "SERVER_HEALTH_PORT")
}

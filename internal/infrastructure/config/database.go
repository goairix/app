package config

import (
	"time"

	"github.com/spf13/viper"
)

// DatabaseConfig 数据库配置
type DatabaseConfig struct {
	// Enabled 控制组件是否初始化。未配置时沿用旧配置的按需加载行为。
	Enabled         *bool         `mapstructure:"enabled"`
	Migration       Migration     `mapstructure:"migration"`
	Driver          string        `mapstructure:"driver"`
	Host            string        `mapstructure:"host"`
	Port            int           `mapstructure:"port"`
	Username        string        `mapstructure:"username"`
	Password        string        `mapstructure:"password"`
	Database        string        `mapstructure:"database"`
	TracerEnable    bool          `mapstructure:"tracer_enable"`      // 启用数据库操作的链路追踪。
	MaxOpenConns    int           `mapstructure:"max_open_conns"`     // 最大打开连接数，0 表示无限制。
	MaxIdleConns    int           `mapstructure:"max_idle_conns"`     // 最大空闲连接数，0 表示归还时关闭。
	ConnMaxLifetime time.Duration `mapstructure:"conn_max_lifetime"`  // 单个连接的最长使用时间，0 表示不设上限。
	ConnMaxIdleTime time.Duration `mapstructure:"conn_max_idle_time"` // 单个空闲连接的最长保留时间，0 表示不设上限。
}

type Migration struct {
	Enabled bool `mapstructure:"enabled"`
}

func databaseBindEnv(v *viper.Viper) {
	_ = v.BindEnv("enabled", "DATABASE_ENABLED")
	_ = v.BindEnv("host", "MAIN_DB_HOST")
	_ = v.BindEnv("port", "MAIN_DB_PORT")
	_ = v.BindEnv("database", "MAIN_DB_DATABASE")
	_ = v.BindEnv("username", "MAIN_DB_USERNAME")
	_ = v.BindEnv("password", "MAIN_DB_PASSWORD")
	_ = v.BindEnv("tracer_enable", "MAIN_DB_TRACER_ENABLE")
	v.SetDefault("max_open_conns", 100)
	v.SetDefault("max_idle_conns", 10)
	v.SetDefault("conn_max_lifetime", time.Hour)
	v.SetDefault("conn_max_idle_time", 10*time.Minute)
	v.SetDefault("host", "127.0.0.1")
	v.SetDefault("port", "3306")
}

package config

import (
	"time"

	"github.com/goairix/observability"
	"github.com/spf13/viper"
)

// Monitor 平台监控配置
type Monitor struct {
	// Enabled allows this component when requested. Nil preserves legacy configurations.
	Enabled        *bool  `mapstructure:"enabled"`
	ServiceName    string `mapstructure:"service_name"`
	ServiceVersion string `mapstructure:"service_version"`
	Tracer         otlp   `mapstructure:"tracer"`
	Metrics        otlp   `mapstructure:"metrics"`
	Log            otlp   `mapstructure:"log"`
}

// tracer 链路追踪配置
type otlp struct {
	OtlpEnabled  bool                   `mapstructure:"otlp_enabled"`
	OtlpProtocol observability.Protocol `mapstructure:"otlp_protocol"`
	OtlpEndpoint string                 `mapstructure:"otlp_endpoint"`
	OtlpInterval time.Duration          `mapstructure:"otlp_interval"`
}

func monitorBindEnv(mon *viper.Viper) {
	_ = mon.BindEnv("enabled", "MONITOR_ENABLED")
	_ = mon.BindEnv("service_name", "MONITOR_SERVICE_NAME")
	_ = mon.BindEnv("service_version", "MONITOR_SERVICE_VERSION")
	_ = mon.BindEnv("tracer.otlp_enabled", "MONITOR_TRACER_OTLP_ENABLED")
	_ = mon.BindEnv("tracer.otlp_protocol", "MONITOR_TRACER_OTLP_PROTOCOL")
	_ = mon.BindEnv("tracer.otlp_endpoint", "MONITOR_TRACER_OTLP_ENDPOINT")
	_ = mon.BindEnv("metrics.otlp_enabled", "MONITOR_METRICS_OTLP_ENABLED")
	_ = mon.BindEnv("metrics.otlp_protocol", "MONITOR_METRICS_OTLP_PROTOCOL")
	_ = mon.BindEnv("metrics.otlp_endpoint", "MONITOR_METRICS_OTLP_ENDPOINT")
	_ = mon.BindEnv("metrics.otlp_interval", "MONITOR_METRICS_OTLP_INTERVAL")
	_ = mon.BindEnv("log.otlp_enabled", "MONITOR_LOG_OTLP_ENABLED")
	_ = mon.BindEnv("log.otlp_protocol", "MONITOR_LOG_OTLP_PROTOCOL")
	_ = mon.BindEnv("log.otlp_endpoint", "MONITOR_LOG_OTLP_ENDPOINT")
	mon.SetDefault("service_name", "")
	mon.SetDefault("service_version", "v1.0.0")
	mon.SetDefault("tracer.otlp_enabled", "false")
	mon.SetDefault("tracer.otlp_protocol", string(observability.ProtocolHTTPProtobuf))
	mon.SetDefault("tracer.otlp_endpoint", "http://127.0.0.1:4318")
	mon.SetDefault("metrics.otlp_enabled", "false")
	mon.SetDefault("metrics.otlp_protocol", string(observability.ProtocolHTTPProtobuf))
	mon.SetDefault("metrics.otlp_endpoint", "http://127.0.0.1:4318")
	mon.SetDefault("log.otlp_enabled", "false")
	mon.SetDefault("log.otlp_protocol", string(observability.ProtocolHTTPProtobuf))
	mon.SetDefault("log.otlp_endpoint", "127.0.0.1:4318")
}

// IsEnabled reports whether local instrumentation and configured exporters may be installed.
func (m Monitor) IsEnabled() bool { return m.Enabled == nil || *m.Enabled }

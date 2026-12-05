package config

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// GRPCClient configures logical downstreams that enabled callers can request.
type GRPCClient struct {
	Targets map[string]GRPCTarget `mapstructure:"targets"` // Keyed by the caller's logical target name.
}

// GRPCTarget selects exactly one way to reach a downstream service.
type GRPCTarget struct {
	Mode        string `mapstructure:"mode"`         // fixed or discovery.
	Address     string `mapstructure:"address"`      // Fixed TCP endpoint, including the port.
	ServiceName string `mapstructure:"service_name"` // Logical gRPC name published in etcd.
}

// ValidateGRPCTarget checks a caller's declaration against the startup snapshot before dialing.
func (cfg *Config) ValidateGRPCTarget(name string) error {
	path := "grpc_client.targets." + name
	target, ok := cfg.GRPCClient.Targets[name]
	if !ok {
		return fmt.Errorf("%s is missing", path)
	}
	switch target.Mode {
	case "fixed":
		if target.ServiceName != "" {
			return fmt.Errorf("%s.service_name conflicts with fixed mode", path)
		}
		host, port, err := net.SplitHostPort(target.Address)
		number, portErr := strconv.ParseUint(port, 10, 16)
		if err != nil || host == "" || strings.ContainsAny(host, "/ \t\n\r") || portErr != nil || number == 0 {
			return fmt.Errorf("%s.address must be a host and numeric TCP port", path)
		}
	case "discovery":
		if target.Address != "" {
			return fmt.Errorf("%s.address conflicts with discovery mode", path)
		}
		// The registry stores names as a single etcd key segment.
		service := target.ServiceName
		if strings.TrimSpace(service) == "" || strings.Contains(service, "/") || service == "." ||
			service == ".." {
			return fmt.Errorf("%s.service_name must be a nonempty registry name", path)
		}
		if strings.Trim(cfg.Etcd.GRPC.Addr, " ,\t\r\n") == "" {
			return fmt.Errorf("%s requires etcd.grpc.addr", path)
		}
	default:
		return fmt.Errorf("%s.mode must be fixed or discovery", path)
	}
	return nil
}

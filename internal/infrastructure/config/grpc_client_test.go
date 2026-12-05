package config

import (
	"strings"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

func TestDecodeAndValidateGRPCTargets(t *testing.T) {
	v := viper.New()
	v.SetConfigType("yaml")
	require.NoError(t, v.ReadConfig(strings.NewReader(`grpc_client:
  targets:
    user: {mode: discovery, service_name: example-user.HelloService}
    file: {mode: fixed, address: "[::1]:9000"}
`)))
	cfg, err := decodeConfig(v)
	require.NoError(t, err)
	require.NoError(t, cfg.ValidateGRPCTarget("user"))
	require.Equal(t, "example-user.HelloService", cfg.GRPCClient.Targets["user"].ServiceName)
	require.NoError(t, cfg.ValidateGRPCTarget("file"))
	require.Equal(t, "[::1]:9000", cfg.GRPCClient.Targets["file"].Address)
	require.ErrorContains(
		t,
		cfg.ValidateGRPCTarget("missing"),
		"grpc_client.targets.missing",
	)
	for _, tc := range []struct {
		target GRPCTarget
		field  string
	}{
		{
			GRPCTarget{},
			"mode",
		},
		{
			GRPCTarget{Mode: "fixed"},
			"address",
		},
		{
			GRPCTarget{
				Mode:    "fixed",
				Address: "bad",
			},
			"address",
		},
		{
			GRPCTarget{
				Mode:        "fixed",
				Address:     "127.0.0.1:9000",
				ServiceName: "file",
			},
			"service_name",
		},
		{
			GRPCTarget{Mode: "discovery"},
			"service_name",
		},
		{
			GRPCTarget{
				Mode:        "discovery",
				ServiceName: "bad/path",
			},
			"service_name",
		},
		{
			GRPCTarget{
				Mode:        "discovery",
				Address:     "host:9000",
				ServiceName: "file",
			},
			"address",
		},
	} {
		cfg.GRPCClient.Targets["bad"] = tc.target
		require.ErrorContains(
			t,
			cfg.ValidateGRPCTarget("bad"),
			"grpc_client.targets.bad."+tc.field,
		)
	}
}

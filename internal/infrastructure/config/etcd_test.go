package config

import (
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestGRPCPublicationConfig(t *testing.T) {
	for _, tc := range []struct {
		name, yaml, env string
		want            bool
	}{
		{
			"old",
			"{}",
			"",
			true,
		},
		{
			"off",
			"{enabled: false}",
			"",
			false,
		},
		{
			"env",
			"{enabled: true}",
			"false",
			false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.env != "" {
				t.Setenv("GRPC_ETCD_ENABLED", tc.env)
			}
			v := viper.New()
			v.SetConfigType("yaml")
			if e := v.ReadConfig(
				strings.NewReader("server: {grpc: {enabled: true}}\netcd: {grpc: " + tc.yaml + "}\n"),
			); e != nil {
				t.Fatal(e)
			}
			c, e := decodeConfig(v)
			if e != nil {
				t.Fatal(e)
			}
			if c.PublishGRPC() != tc.want {
				t.Fatalf("PublishGRPC=%v", c.PublishGRPC())
			}
			c.Server.GRPC.Enabled = false
			if c.PublishGRPC() {
				t.Fatal("disabled listener published")
			}
		})
	}
}

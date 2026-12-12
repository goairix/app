package config

import (
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

func TestStorageConfigYAMLAndEnvBinding(t *testing.T) {
	v := viper.New()
	v.SetConfigType("yaml")
	const yamlCfg = `
storage:
  enabled: true
  driver: ali_oss
  sub_path: tenants/a
  cdn_domain: https://cdn.example.com
  sign_expires: 30m
  local:
    root_path: data/uploads
    temp_dir: data/tmp
    base_url: https://files.example.com/uploads
    multipart_storage: redis
    multipart_key_prefix: "custom:mp:"
    static_enabled: true
  ali_oss:
    region: cn-hangzhou
    endpoint: https://oss-cn-hangzhou.aliyuncs.com
    internal_endpoint: https://oss-cn-hangzhou-internal.aliyuncs.com
    with_internal_endpoint: true
    access_key: ak-oss
    access_secret: sk-oss
    bucket: bucket-oss
    use_path_style: true
    access_mode: public-read
  hw_obs:
    endpoint: https://obs.cn-north-4.myhuaweicloud.com
    internal_endpoint: https://obs.internal
    access_key: ak-obs
    access_secret: sk-obs
    bucket: bucket-obs
  tx_cos:
    bucket_url: https://example-1250000000.cos.ap-guangzhou.myqcloud.com
    access_key: sid
    access_secret: skey
  s3:
    region: us-east-1
    endpoint: http://127.0.0.1:9000
    access_key: ak-s3
    access_secret: sk-s3
    bucket: bucket-s3
    use_path_style: true
file:
  direct_upload:
    ticket_ttl: 20m
  policy:
    image:
      allow_exts: [".PNG", "webp"]
      max_size: 1048576
`
	require.NoError(t, v.ReadConfig(strings.NewReader(yamlCfg)))
	t.Setenv("HW_OBS_ENDPOINT", "https://obs-env.myhuaweicloud.com")
	t.Setenv("HW_OBS_BUCKET", "bucket-env")

	cfg, err := decodeConfig(v)
	require.NoError(t, err)

	require.Equal(t, "ali_oss", cfg.Storage.Driver)
	require.Equal(t, "tenants/a", cfg.Storage.SubPath)
	require.Equal(t, "https://cdn.example.com", cfg.Storage.CdnDomain)
	require.Equal(t, 30*time.Minute, cfg.Storage.EffectiveSignExpires())

	require.Equal(t, "data/uploads", cfg.Storage.Local.Root())
	require.Equal(t, "data/tmp", cfg.Storage.Local.TempDir)
	require.Equal(t, "https://files.example.com/uploads", cfg.Storage.Local.BaseURL)
	require.Equal(t, "redis", cfg.Storage.Local.MultipartStorage)
	require.Equal(t, "custom:mp:", cfg.Storage.Local.EffectiveMultipartKeyPrefix())
	require.True(t, cfg.Storage.Local.StaticEnabled)

	require.Equal(t, "cn-hangzhou", cfg.Storage.AliOss.Region)
	require.Equal(t, "ak-oss", cfg.Storage.AliOss.AccessKey)
	require.Equal(t, "sk-oss", cfg.Storage.AliOss.AccessSecret)
	require.Equal(t, "https://oss-cn-hangzhou-internal.aliyuncs.com", cfg.Storage.AliOss.InternalEndpoint)
	require.True(t, cfg.Storage.AliOss.WithInternalEndpoint)
	require.True(t, cfg.Storage.AliOss.UsePathStyle)
	require.Equal(t, "public-read", cfg.Storage.AliOss.AccessMode)

	// HW_OBS_ENDPOINT and HW_OBS_BUCKET must stay independent.
	require.Equal(t, "https://obs-env.myhuaweicloud.com", cfg.Storage.HwObs.Endpoint)
	require.Equal(t, "bucket-env", cfg.Storage.HwObs.Bucket)

	require.Equal(t, "https://example-1250000000.cos.ap-guangzhou.myqcloud.com", cfg.Storage.TxCos.BucketURL)
	require.Equal(t, "us-east-1", cfg.Storage.S3.Region)
	require.True(t, cfg.Storage.S3.UsePathStyle)

	require.Equal(t, 20*time.Minute, cfg.File.DirectUpload.EffectiveTicketTTL())
	policy := cfg.File.EffectivePolicy()
	require.Equal(t, []string{"png", "webp"}, policy.Image.AllowExts)
	require.Equal(t, int64(1048576), policy.Image.MaxSize)
	// Unspecified categories inherit defaults.
	require.Contains(t, policy.Document.AllowExts, "csv")
	require.Equal(t, AmsFileAllow.Document.AllowCapacitySize.ToInt(), policy.Document.MaxSize)
}

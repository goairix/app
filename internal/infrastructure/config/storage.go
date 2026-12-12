package config

import (
	"time"

	"github.com/spf13/viper"
)

// Storage 文件存储配置。
type Storage struct {
	// Enabled 控制组件是否初始化。未配置时沿用旧配置的按需加载行为。
	Enabled *bool `mapstructure:"enabled"`
	// Driver 存储驱动：local | memory | minio | ali_oss | hw_obs | tx_cos | s3。
	Driver string `mapstructure:"driver"`
	// SubPath 可选逻辑子路径前缀，对上层业务路径完全透明。
	SubPath string `mapstructure:"sub_path"`
	// CdnDomain 对外访问或预签名替换的 CDN / 公网域名（需包含协议，如 https://cdn.example.com）。
	CdnDomain string `mapstructure:"cdn_domain"`
	// SignExpires 预签名 GET/PUT/POST URL 的默认有效期，零值时回退 15 分钟。
	SignExpires time.Duration `mapstructure:"sign_expires"`
	Local       local         `mapstructure:"local"`
	MinIO       cloudStorage  `mapstructure:"minio"`
	AliOss      cloudStorage  `mapstructure:"ali_oss"`
	HwObs       cloudStorage  `mapstructure:"hw_obs"`
	TxCos       cloudStorage  `mapstructure:"tx_cos"`
	S3          cloudStorage  `mapstructure:"s3"`
}

// EffectiveSignExpires 返回有效的预签名默认过期时间。
func (s Storage) EffectiveSignExpires() time.Duration {
	if s.SignExpires <= 0 {
		return 15 * time.Minute
	}
	return s.SignExpires
}

type local struct {
	// RootPath 本地存储根目录。
	RootPath string `mapstructure:"root_path"`
	// TempDir 分片临时文件目录，留空时默认使用 <RootPath>/.fs/multipart/parts。
	TempDir string `mapstructure:"temp_dir"`
	// BaseURL 本地驱动对外访问基础 URL；非空时启用 fs.URLResolver。
	BaseURL string `mapstructure:"base_url"`
	// MultipartStorage 分片状态存储类型：file | redis。
	MultipartStorage string `mapstructure:"multipart_storage"`
	// MultipartKeyPrefix Redis 分片状态键前缀，默认 "fs:multipart:"。
	MultipartKeyPrefix string `mapstructure:"multipart_key_prefix"`
	// StaticEnabled 是否开启本地静态资源服务（/uploads）。
	StaticEnabled bool `mapstructure:"static_enabled"`
}

// Root returns the local file root shared by storage and HTTP. Static serving defaults to uploads.
func (l local) Root() string {
	if l.StaticEnabled && l.RootPath == "" {
		return "uploads"
	}
	return l.RootPath
}

// EffectiveMultipartKeyPrefix 返回 Redis 分片状态存储的键前缀。
func (l local) EffectiveMultipartKeyPrefix() string {
	if l.MultipartKeyPrefix == "" {
		return "fs:multipart:"
	}
	return l.MultipartKeyPrefix
}

type cloudStorage struct {
	// AccessKey 访问密钥 ID（COS 为 SecretID）。
	AccessKey string `mapstructure:"access_key"`
	// AccessSecret 访问密钥 Secret（COS 为 SecretKey）。
	AccessSecret string `mapstructure:"access_secret"`
	// Endpoint 服务端点地址。
	Endpoint string `mapstructure:"endpoint"`
	// InternalEndpoint 内网服务端点地址，启用 WithInternalEndpoint 时优先使用。
	InternalEndpoint string `mapstructure:"internal_endpoint"`
	// WithInternalEndpoint 是否通过内网端点读写对象存储。
	WithInternalEndpoint bool `mapstructure:"with_internal_endpoint"`
	// Bucket 存储桶名称。
	Bucket string `mapstructure:"bucket"`
	// BucketURL 腾讯云 COS 完整存储桶地址（如 https://example-1250000000.cos.ap-guangzhou.myqcloud.com）。
	BucketURL string `mapstructure:"bucket_url"`
	// Region 区域标识（ali_oss v2 V4 签名必填，如 cn-hangzhou）。
	Region string `mapstructure:"region"`
	// UseSSL 是否启用 HTTPS（MinIO 生效）。
	UseSSL bool `mapstructure:"use_ssl"`
	// UsePathStyle 是否启用路径风格访问（S3 兼容存储如 MinIO/Ceph/SeaweedFS 建议开启）。
	UsePathStyle bool `mapstructure:"use_path_style"`
	// EnsureBucket 是否在初始化时检查并自动创建存储桶（MinIO 生效）。
	EnsureBucket bool `mapstructure:"ensure_bucket"`
	// AccessMode 访问模式：private | public-read。
	AccessMode string `mapstructure:"access_mode"`
}

func storageBindEnv(d *viper.Viper) {
	_ = d.BindEnv("enabled", "STORAGE_ENABLED")
	_ = d.BindEnv("driver", "STORAGE_DRIVER")
	_ = d.BindEnv("sub_path", "STORAGE_SUB_PATH")
	_ = d.BindEnv("cdn_domain", "STORAGE_CDN_DOMAIN")
	_ = d.BindEnv("sign_expires", "STORAGE_SIGN_EXPIRES")

	_ = d.BindEnv("local.root_path", "LOCAL_ROOT_PATH")
	_ = d.BindEnv("local.temp_dir", "LOCAL_TEMP_DIR")
	_ = d.BindEnv("local.base_url", "LOCAL_BASE_URL")
	_ = d.BindEnv("local.multipart_storage", "LOCAL_MULTIPART_STORAGE")
	_ = d.BindEnv("local.multipart_key_prefix", "LOCAL_MULTIPART_KEY_PREFIX")
	_ = d.BindEnv("local.static_enabled", "LOCAL_STATIC_ENABLED")

	_ = d.BindEnv("minio.access_key", "MINIO_ACCESS_KEY")
	_ = d.BindEnv("minio.access_secret", "MINIO_SECRET_KEY")
	_ = d.BindEnv("minio.bucket", "MINIO_BUCKET")
	_ = d.BindEnv("minio.endpoint", "MINIO_ENDPOINT")
	_ = d.BindEnv("minio.internal_endpoint", "MINIO_INTERNAL_ENDPOINT")
	_ = d.BindEnv("minio.with_internal_endpoint", "MINIO_WITH_INTERNAL_ENDPOINT")
	_ = d.BindEnv("minio.region", "MINIO_REGION")
	_ = d.BindEnv("minio.use_ssl", "MINIO_USE_SSL")
	_ = d.BindEnv("minio.ensure_bucket", "MINIO_ENSURE_BUCKET")
	_ = d.BindEnv("minio.access_mode", "MINIO_ACCESS_MODE")

	_ = d.BindEnv("ali_oss.access_key", "ALI_OSS_ACCESS_ID")
	_ = d.BindEnv("ali_oss.access_secret", "ALI_OSS_ACCESS_KEY")
	_ = d.BindEnv("ali_oss.bucket", "ALI_OSS_BUCKET")
	_ = d.BindEnv("ali_oss.endpoint", "ALI_OSS_ENDPOINT")
	_ = d.BindEnv("ali_oss.internal_endpoint", "ALI_OSS_INTERNAL_ENDPOINT")
	_ = d.BindEnv("ali_oss.with_internal_endpoint", "ALI_OSS_WITH_INTERNAL_ENDPOINT")
	_ = d.BindEnv("ali_oss.region", "ALI_OSS_REGION")
	_ = d.BindEnv("ali_oss.use_path_style", "ALI_OSS_USE_PATH_STYLE")
	_ = d.BindEnv("ali_oss.access_mode", "ALI_OSS_ACCESS_MODE")

	_ = d.BindEnv("hw_obs.access_key", "HW_OBS_ACCESS_KEY")
	_ = d.BindEnv("hw_obs.access_secret", "HW_OBS_SECRET_KEY")
	_ = d.BindEnv("hw_obs.bucket", "HW_OBS_BUCKET")
	_ = d.BindEnv("hw_obs.endpoint", "HW_OBS_ENDPOINT")
	_ = d.BindEnv("hw_obs.internal_endpoint", "HW_OBS_INTERNAL_ENDPOINT")
	_ = d.BindEnv("hw_obs.with_internal_endpoint", "HW_OBS_WITH_INTERNAL_ENDPOINT")
	_ = d.BindEnv("hw_obs.use_path_style", "HW_OBS_USE_PATH_STYLE")
	_ = d.BindEnv("hw_obs.access_mode", "HW_OBS_ACCESS_MODE")

	_ = d.BindEnv("tx_cos.access_key", "TX_COS_ACCESS_KEY")
	_ = d.BindEnv("tx_cos.access_secret", "TX_COS_SECRET_KEY")
	_ = d.BindEnv("tx_cos.bucket", "TX_COS_BUCKET")
	_ = d.BindEnv("tx_cos.bucket_url", "TX_COS_BUCKET_URL")
	_ = d.BindEnv("tx_cos.endpoint", "TX_COS_ENDPOINT")
	_ = d.BindEnv("tx_cos.internal_endpoint", "TX_COS_INTERNAL_ENDPOINT")
	_ = d.BindEnv("tx_cos.with_internal_endpoint", "TX_COS_WITH_INTERNAL_ENDPOINT")
	_ = d.BindEnv("tx_cos.access_mode", "TX_COS_ACCESS_MODE")

	_ = d.BindEnv("s3.access_key", "S3_ACCESS_KEY")
	_ = d.BindEnv("s3.access_secret", "S3_SECRET_KEY")
	_ = d.BindEnv("s3.bucket", "S3_BUCKET")
	_ = d.BindEnv("s3.region", "S3_REGION")
	_ = d.BindEnv("s3.endpoint", "S3_ENDPOINT")
	_ = d.BindEnv("s3.internal_endpoint", "S3_INTERNAL_ENDPOINT")
	_ = d.BindEnv("s3.with_internal_endpoint", "S3_WITH_INTERNAL_ENDPOINT")
	_ = d.BindEnv("s3.use_path_style", "S3_USE_PATH_STYLE")
	_ = d.BindEnv("s3.access_mode", "S3_ACCESS_MODE")

	d.SetDefault("driver", "local")
	d.SetDefault("sign_expires", 15*time.Minute)
	d.SetDefault("local.multipart_storage", "file")
	d.SetDefault("local.multipart_key_prefix", "fs:multipart:")
	d.SetDefault("minio.access_mode", "private")
	d.SetDefault("ali_oss.access_mode", "private")
	d.SetDefault("hw_obs.access_mode", "private")
	d.SetDefault("tx_cos.access_mode", "private")
	d.SetDefault("s3.access_mode", "private")
}

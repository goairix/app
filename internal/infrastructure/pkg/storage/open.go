package storage

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/goairix/fs/driver/alioss/v2"
	"github.com/goairix/fs/driver/hwobs/v2"
	"github.com/goairix/fs/driver/minio/v2"
	"github.com/goairix/fs/driver/s3/v2"
	"github.com/goairix/fs/driver/txcos/v2"
	otelfs "github.com/goairix/fs/observability/otel/v2"
	"github.com/goairix/fs/v2"
	"github.com/goairix/fs/v2/driver/local"
	"github.com/goairix/fs/v2/memfs"
	"go.opentelemetry.io/otel/metric/noop"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/redis"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/trace"
)

// Init 以无需外部 Redis 客户端的方式打开存储（适用于非本地 Redis 分片场景与单元测试）。
func Init(c *config.Config) (*Storage, error) {
	return Open(c, nil)
}

// Open 根据应用配置初始化 fs/v2 存储驱动并包装 OpenTelemetry 可观测性装饰器。
// 当 local.multipart_storage == "redis" 时必须传入有效的 main Redis 客户端。
func Open(c *config.Config, main redis.Client) (*Storage, error) {
	if c == nil {
		return nil, errors.New("storage configuration is nil")
	}

	drv, accessMode, err := buildDriver(c, main)
	if err != nil {
		return nil, err
	}

	wrapped := wrapTelemetry(drv, c.Storage.Driver, c.Monitor.IsEnabled())
	publicDomain := resolvePublicCDNDomain(c)
	return New(
		c.Storage.Driver,
		wrapped,
		WithCDNDomain(publicDomain),
		WithSignExpires(c.Storage.EffectiveSignExpires()),
		WithAccessMode(accessMode),
	), nil
}

// resolvePublicCDNDomain 确定对外生成访问/预签名 URL 时使用的公网域名。
// 优先使用显式配置的 cdn_domain；若开启了内网端点但未配置 cdn_domain，则尝试从公网 endpoint / bucket_url 推导，
// 避免将内网存储地址暴露给浏览器或外部客户端。
func resolvePublicCDNDomain(c *config.Config) string {
	if cdn := strings.TrimSpace(c.Storage.CdnDomain); cdn != "" {
		return cdn
	}
	st := c.Storage
	switch st.Driver {
	case "minio":
		if st.MinIO.WithInternalEndpoint && strings.TrimSpace(st.MinIO.Endpoint) != "" {
			return formatEndpointOrigin(st.MinIO.Endpoint, st.MinIO.UseSSL, st.MinIO.Bucket, true)
		}
	case "ali_oss":
		if st.AliOss.WithInternalEndpoint {
			ep := strings.TrimSpace(st.AliOss.Endpoint)
			if ep == "" && strings.TrimSpace(st.AliOss.Region) != "" {
				ep = fmt.Sprintf("oss-%s.aliyuncs.com", strings.TrimSpace(st.AliOss.Region))
			}
			if ep != "" {
				return formatEndpointOrigin(ep, true, st.AliOss.Bucket, st.AliOss.UsePathStyle)
			}
		}
	case "hw_obs":
		if st.HwObs.WithInternalEndpoint && strings.TrimSpace(st.HwObs.Endpoint) != "" {
			return formatEndpointOrigin(st.HwObs.Endpoint, true, st.HwObs.Bucket, st.HwObs.UsePathStyle)
		}
	case "tx_cos":
		if st.TxCos.WithInternalEndpoint {
			pub := strings.TrimSpace(st.TxCos.BucketURL)
			if pub == "" {
				pub = strings.TrimSpace(st.TxCos.Endpoint)
			}
			if pub != "" {
				return strings.TrimRight(pub, "/")
			}
		}
	case "s3":
		if st.S3.WithInternalEndpoint {
			ep := strings.TrimSpace(st.S3.Endpoint)
			if ep == "" && strings.TrimSpace(st.S3.Region) != "" {
				ep = fmt.Sprintf("s3.%s.amazonaws.com", strings.TrimSpace(st.S3.Region))
			}
			if ep != "" {
				return formatEndpointOrigin(ep, true, st.S3.Bucket, st.S3.UsePathStyle)
			}
		}
	}
	return ""
}

func formatEndpointOrigin(rawEndpoint string, useSSL bool, bucket string, usePathStyle bool) string {
	ep := strings.TrimRight(strings.TrimSpace(rawEndpoint), "/")
	if ep == "" {
		return ""
	}
	scheme := "http"
	if useSSL {
		scheme = "https"
	}
	host := ep
	if strings.Contains(ep, "://") {
		if u, err := url.Parse(ep); err == nil && u.Host != "" {
			host = u.Host
			if u.Scheme != "" {
				scheme = u.Scheme
			}
		}
	}
	if usePathStyle || bucket == "" {
		if bucket != "" {
			return fmt.Sprintf("%s://%s/%s", scheme, host, bucket)
		}
		return fmt.Sprintf("%s://%s", scheme, host)
	}
	return fmt.Sprintf("%s://%s.%s", scheme, bucket, host)
}

func wrapTelemetry(drv fs.FS, driverName string, monitorEnabled bool) fs.FS {
	opts := []otelfs.Option{
		otelfs.WithDriverName(driverName),
	}
	if !monitorEnabled {
		opts = append(
			opts,
			otelfs.WithTracerProvider(trace.PropagationProvider()),
			otelfs.WithMeterProvider(noop.NewMeterProvider()),
		)
	}
	return otelfs.Wrap(drv, opts...)
}

func buildDriver(c *config.Config, main redis.Client) (fs.FS, fs.AccessMode, error) {
	st := c.Storage
	switch st.Driver {
	case "local":
		return buildLocalDriver(c, main)
	case "memory":
		if _, err := fs.NewPathScope(st.SubPath); err != nil {
			return nil, fs.Private, err
		}
		var opts []memfs.Option
		if st.SubPath != "" {
			opts = append(opts, memfs.WithSubPath(st.SubPath))
		}
		if st.CdnDomain != "" {
			opts = append(opts, memfs.WithBaseURL(st.CdnDomain))
		}
		opts = append(opts, memfs.WithAccessMode(fs.PublicRead))
		return memfs.New(opts...), fs.PublicRead, nil
	case "minio":
		mode, err := parseAccessMode(st.MinIO.AccessMode)
		if err != nil {
			return nil, fs.Private, err
		}
		drv, err := minio.New(minio.Config{
			Endpoint:        resolveEndpoint(st.MinIO.Endpoint, st.MinIO.InternalEndpoint, st.MinIO.WithInternalEndpoint),
			AccessKeyID:     st.MinIO.AccessKey,
			SecretAccessKey: st.MinIO.AccessSecret,
			UseSSL:          st.MinIO.UseSSL,
			BucketName:      st.MinIO.Bucket,
			Location:        st.MinIO.Region,
			SubPath:         st.SubPath,
			AccessMode:      mode,
			EnsureBucket:    st.MinIO.EnsureBucket,
		})
		return drv, mode, err
	case "ali_oss":
		mode, err := parseAccessMode(st.AliOss.AccessMode)
		if err != nil {
			return nil, fs.Private, err
		}
		drv, err := alioss.New(alioss.Config{
			Region:          st.AliOss.Region,
			Endpoint:        resolveEndpoint(st.AliOss.Endpoint, st.AliOss.InternalEndpoint, st.AliOss.WithInternalEndpoint),
			AccessKeyID:     st.AliOss.AccessKey,
			SecretAccessKey: st.AliOss.AccessSecret,
			BucketName:      st.AliOss.Bucket,
			SubPath:         st.SubPath,
			UsePathStyle:    st.AliOss.UsePathStyle,
			AccessMode:      mode,
		})
		return drv, mode, err
	case "hw_obs":
		mode, err := parseAccessMode(st.HwObs.AccessMode)
		if err != nil {
			return nil, fs.Private, err
		}
		drv, err := hwobs.New(hwobs.Config{
			Endpoint:        resolveEndpoint(st.HwObs.Endpoint, st.HwObs.InternalEndpoint, st.HwObs.WithInternalEndpoint),
			AccessKeyID:     st.HwObs.AccessKey,
			SecretAccessKey: st.HwObs.AccessSecret,
			BucketName:      st.HwObs.Bucket,
			SubPath:         st.SubPath,
			UsePathStyle:    st.HwObs.UsePathStyle,
			AccessMode:      mode,
		})
		return drv, mode, err
	case "tx_cos":
		mode, err := parseAccessMode(st.TxCos.AccessMode)
		if err != nil {
			return nil, fs.Private, err
		}
		publicBucketURL := strings.TrimSpace(st.TxCos.BucketURL)
		if publicBucketURL == "" {
			// 向后兼容旧配置中通过 endpoint 填写 BucketURL 的写法。
			publicBucketURL = strings.TrimSpace(st.TxCos.Endpoint)
		}
		drv, err := txcos.New(txcos.Config{
			BucketURL:  resolveEndpoint(publicBucketURL, st.TxCos.InternalEndpoint, st.TxCos.WithInternalEndpoint),
			SecretID:   st.TxCos.AccessKey,
			SecretKey:  st.TxCos.AccessSecret,
			SubPath:    st.SubPath,
			AccessMode: mode,
		})
		return drv, mode, err
	case "s3":
		mode, err := parseAccessMode(st.S3.AccessMode)
		if err != nil {
			return nil, fs.Private, err
		}
		drv, err := s3.New(s3.Config{
			Region:          st.S3.Region,
			Endpoint:        resolveEndpoint(st.S3.Endpoint, st.S3.InternalEndpoint, st.S3.WithInternalEndpoint),
			AccessKeyID:     st.S3.AccessKey,
			SecretAccessKey: st.S3.AccessSecret,
			BucketName:      st.S3.Bucket,
			SubPath:         st.SubPath,
			UsePathStyle:    st.S3.UsePathStyle,
			AccessMode:      mode,
		})
		return drv, mode, err
	default:
		return nil, fs.Private, fmt.Errorf("unknown storage driver: %s", st.Driver)
	}
}

func buildLocalDriver(c *config.Config, main redis.Client) (fs.FS, fs.AccessMode, error) {
	st := c.Storage
	var mpStorage local.MultipartStorage
	switch strings.ToLower(strings.TrimSpace(st.Local.MultipartStorage)) {
	case "", "file":
		// 使用 driver/local 默认原子文件实现（<RootPath>/.fs/multipart/state）。
	case "redis":
		if main == nil {
			return nil, fs.Private, errors.New("storage.local.multipart_storage requires Redis")
		}
		var err error
		mpStorage, err = NewRedisMultipartStorage(main, st.Local.EffectiveMultipartKeyPrefix(), 0)
		if err != nil {
			return nil, fs.Private, err
		}
	default:
		return nil, fs.Private, fmt.Errorf(
			"unsupported storage.local.multipart_storage %q: %w",
			st.Local.MultipartStorage,
			fs.ErrInvalidArgument,
		)
	}

	baseURL := resolveLocalBaseURL(c)
	drv, err := local.New(local.Config{
		RootPath:         st.Local.Root(),
		SubPath:          st.SubPath,
		TempDir:          st.Local.TempDir,
		MultipartStorage: mpStorage,
		BaseURL:          baseURL,
		AccessMode:       fs.PublicRead,
	})
	return drv, fs.PublicRead, err
}

func resolveLocalBaseURL(c *config.Config) string {
	if base := strings.TrimSpace(c.Storage.Local.BaseURL); base != "" {
		return base
	}
	if cdn := strings.TrimSpace(c.Storage.CdnDomain); cdn != "" {
		return cdn
	}
	if c.Storage.Local.StaticEnabled {
		if domain := strings.TrimRight(strings.TrimSpace(c.App.Domain), "/"); domain != "" {
			return domain + "/uploads"
		}
	}
	return ""
}

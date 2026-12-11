package storage

import (
	"errors"

	"github.com/goairix/fs"
	"github.com/goairix/fs/driver/local"
	multipartredis "github.com/goairix/fs/driver/local/redis"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/redis"
)

// Init opens storage with file-backed multipart state when no external client is needed.
func Init(c *config.Config) (*Storage, error) { return Open(c, nil) }

// Open binds the storage driver to the Redis client acquired by this application.
func Open(c *config.Config, main redis.Client) (*Storage, error) {
	var localMultipartStorage local.MultipartStorage
	if c.Storage.Driver == "local" {
		switch c.Storage.Local.MultipartStorage {
		case "redis":
			if main == nil {
				return nil, errors.New("storage.local.multipart_storage requires Redis")
			}
			localMultipartStorage = multipartredis.New(main, "")
		default:
			// 默认为文件
			localMultipartStorage = nil
		}
	}

	cfg := Config{
		Driver:    c.Storage.Driver,
		CdnDomain: c.Storage.CdnDomain,
		Local: Local{
			RootPath:         c.Storage.Local.Root(),
			MultipartStorage: localMultipartStorage,
		},
		Minio: CloudStorage{
			AccessKey:            c.Storage.MinIO.AccessKey,
			AccessSecret:         c.Storage.MinIO.AccessSecret,
			Bucket:               c.Storage.MinIO.Bucket,
			Endpoint:             c.Storage.MinIO.Endpoint,
			InternalEndpoint:     c.Storage.MinIO.InternalEndpoint,
			WithInternalEndpoint: c.Storage.MinIO.WithInternalEndpoint,
			Region:               c.Storage.MinIO.Region,
			UseSSL:               c.Storage.MinIO.UseSSL,
			AccessMode:           AccessMode(c.Storage.MinIO.AccessMode),
		},
		HwObs: CloudStorage{
			AccessKey:            c.Storage.HwObs.AccessKey,
			AccessSecret:         c.Storage.HwObs.AccessSecret,
			Bucket:               c.Storage.HwObs.Bucket,
			Endpoint:             c.Storage.HwObs.Endpoint,
			InternalEndpoint:     c.Storage.HwObs.InternalEndpoint,
			WithInternalEndpoint: c.Storage.HwObs.WithInternalEndpoint,
			Region:               c.Storage.HwObs.Region,
			UseSSL:               c.Storage.HwObs.UseSSL,
			AccessMode:           AccessMode(c.Storage.HwObs.AccessMode),
		},
		AliOss: CloudStorage{
			AccessKey:            c.Storage.AliOss.AccessKey,
			AccessSecret:         c.Storage.AliOss.AccessSecret,
			Bucket:               c.Storage.AliOss.Bucket,
			Endpoint:             c.Storage.AliOss.Endpoint,
			InternalEndpoint:     c.Storage.AliOss.InternalEndpoint,
			WithInternalEndpoint: c.Storage.AliOss.WithInternalEndpoint,
			Region:               c.Storage.AliOss.Region,
			UseSSL:               c.Storage.AliOss.UseSSL,
			AccessMode:           AccessMode(c.Storage.AliOss.AccessMode),
		},
		TxCos: CloudStorage{
			AccessKey:            c.Storage.TxCos.AccessKey,
			AccessSecret:         c.Storage.TxCos.AccessSecret,
			Bucket:               c.Storage.TxCos.Bucket,
			Endpoint:             c.Storage.TxCos.Endpoint,
			InternalEndpoint:     c.Storage.TxCos.InternalEndpoint,
			WithInternalEndpoint: c.Storage.TxCos.WithInternalEndpoint,
			Region:               c.Storage.TxCos.Region,
			UseSSL:               c.Storage.TxCos.UseSSL,
			AccessMode:           AccessMode(c.Storage.TxCos.AccessMode),
		},
		S3: CloudStorage{
			AccessKey:            c.Storage.S3.AccessKey,
			AccessSecret:         c.Storage.S3.AccessSecret,
			Bucket:               c.Storage.S3.Bucket,
			Endpoint:             c.Storage.S3.Endpoint,
			InternalEndpoint:     c.Storage.S3.InternalEndpoint,
			WithInternalEndpoint: c.Storage.S3.WithInternalEndpoint,
			Region:               c.Storage.S3.Region,
			AccessMode:           AccessMode(c.Storage.S3.AccessMode),
		},
	}

	driver, err := generateStorageDriver(cfg)
	if err != nil {
		return nil, err
	}
	var cdnOpts []fs.Option
	if cfg.CdnDomain != "" {
		cdnOpts = []fs.Option{fs.WithCdnDomain(cfg.CdnDomain)}
	}
	s := &Storage{
		driver:    driver,
		cdnDomain: cfg.CdnDomain,
		cdnOpts:   cdnOpts,
	}
	return s, nil
}

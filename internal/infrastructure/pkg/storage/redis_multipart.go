package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/goairix/fs/v2"
	"github.com/goairix/fs/v2/driver/local"
	goredis "github.com/redis/go-redis/v9"

	"github.com/goairix/app/internal/infrastructure/pkg/redis"
)

const (
	defaultMultipartKeyPrefix = "fs:multipart:"
	// defaultMultipartStateTTL 为 Redis 中的本地分片状态设置兜底过期时间，防止异常崩溃永久残留。
	defaultMultipartStateTTL = 7 * 24 * time.Hour
	scanBatchSize            = 100
	redisMetaField           = "meta"
	redisPartFieldPrefix     = "part:"
)

type multipartMeta struct {
	Path       string    `json:"path"`
	UploadID   string    `json:"upload_id"`
	CreateTime time.Time `json:"create_time"`
}

// RedisMultipartStorage 基于项目 Redis 客户端实现 fs/v2 本地驱动的分片状态存储。
// 采用 Redis Hash（meta + part:<number>）按分片粒度写入，避免多实例并发上传不同分片时整对象覆盖丢失状态。
type RedisMultipartStorage struct {
	client redis.Client
	prefix string
	ttl    time.Duration
}

var _ local.MultipartStorage = (*RedisMultipartStorage)(nil)

// NewRedisMultipartStorage 创建 Redis 分片状态存储器。
// prefix 为空时默认使用 "fs:multipart:"；ttl <= 0 时默认使用 7 天兜底过期时间。
func NewRedisMultipartStorage(
	client redis.Client,
	prefix string,
	ttl time.Duration,
) (*RedisMultipartStorage, error) {
	if client == nil {
		return nil, fmt.Errorf("storage: redis client is nil: %w", fs.ErrInvalidArgument)
	}
	if prefix == "" {
		prefix = defaultMultipartKeyPrefix
	}
	if ttl <= 0 {
		ttl = defaultMultipartStateTTL
	}
	return &RedisMultipartStorage{
		client: client,
		prefix: prefix,
		ttl:    ttl,
	}, nil
}

func (s *RedisMultipartStorage) key(uploadID string) (string, error) {
	if uploadID == "" || strings.ContainsAny(uploadID, `/\`) ||
		strings.Contains(uploadID, "..") || strings.ContainsRune(uploadID, 0) {
		return "", fmt.Errorf("storage: invalid upload ID %q: %w", uploadID, fs.ErrInvalidArgument)
	}
	return s.prefix + uploadID, nil
}

// Save 按 Hash 字段粒度持久化分片上传状态（meta + 各分片），并刷新兜底 TTL。
func (s *RedisMultipartStorage) Save(ctx context.Context, upload *local.MultipartState) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if upload == nil {
		return fmt.Errorf("storage: nil multipart state: %w", fs.ErrInvalidArgument)
	}
	key, err := s.key(upload.UploadID)
	if err != nil {
		return err
	}

	metaBytes, err := json.Marshal(multipartMeta{
		Path:       upload.Path,
		UploadID:   upload.UploadID,
		CreateTime: upload.CreateTime,
	})
	if err != nil {
		return fmt.Errorf("storage: marshal multipart meta: %w", err)
	}

	fields := make(map[string]any, len(upload.Parts)+1)
	fields[redisMetaField] = metaBytes
	for num, part := range upload.Parts {
		partBytes, merr := json.Marshal(part)
		if merr != nil {
			return fmt.Errorf("storage: marshal multipart part %d: %w", num, merr)
		}
		fields[redisPartFieldPrefix+strconv.Itoa(num)] = partBytes
	}

	pipe := s.client.TxPipeline()
	pipe.HSet(ctx, key, fields)
	pipe.Expire(ctx, key, s.ttl)
	_, err = pipe.Exec(ctx)
	return err
}

// Get 读取分片上传状态，不存在时返回包装了 fs.ErrNotFound 的错误。
func (s *RedisMultipartStorage) Get(ctx context.Context, uploadID string) (*local.MultipartState, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key, err := s.key(uploadID)
	if err != nil {
		return nil, err
	}
	return s.getByKey(ctx, key, uploadID)
}

func (s *RedisMultipartStorage) getByKey(
	ctx context.Context,
	key string,
	uploadID string,
) (*local.MultipartState, error) {
	raw, err := s.client.HGetAll(ctx, key).Result()
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("storage: upload %q: %w", uploadID, fs.ErrNotFound)
	}
	metaStr, ok := raw[redisMetaField]
	if !ok {
		return nil, fmt.Errorf("storage: corrupt multipart state %q: %w", uploadID, fs.ErrNotFound)
	}
	var meta multipartMeta
	if err = json.Unmarshal([]byte(metaStr), &meta); err != nil {
		return nil, fmt.Errorf("storage: unmarshal multipart meta %q: %w", uploadID, err)
	}
	state := &local.MultipartState{
		Path:       meta.Path,
		UploadID:   meta.UploadID,
		CreateTime: meta.CreateTime,
		Parts:      make(map[int]local.PartState, len(raw)-1),
	}
	for field, val := range raw {
		numStr, isPart := strings.CutPrefix(field, redisPartFieldPrefix)
		if !isPart {
			continue
		}
		num, perr := strconv.Atoi(numStr)
		if perr != nil {
			continue
		}
		var part local.PartState
		if uerr := json.Unmarshal([]byte(val), &part); uerr != nil {
			return nil, fmt.Errorf("storage: unmarshal multipart part %d: %w", num, uerr)
		}
		state.Parts[num] = part
	}
	return state, nil
}

// Delete 幂等删除分片上传状态。
func (s *RedisMultipartStorage) Delete(ctx context.Context, uploadID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	key, err := s.key(uploadID)
	if err != nil {
		return err
	}
	return s.client.Del(ctx, key).Err()
}

// List 使用 SCAN 扫描所有未完成的分片上传状态（支持单机、哨兵及集群模式）。
func (s *RedisMultipartStorage) List(ctx context.Context) ([]*local.MultipartState, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	pattern := s.prefix + "*"
	keys, err := s.scanKeys(ctx, pattern)
	if err != nil {
		return nil, err
	}
	uploads := make([]*local.MultipartState, 0, len(keys))
	for _, key := range keys {
		uploadID := strings.TrimPrefix(key, s.prefix)
		state, gerr := s.getByKey(ctx, key, uploadID)
		if gerr != nil {
			if errors.Is(gerr, fs.ErrNotFound) {
				continue
			}
			return nil, gerr
		}
		uploads = append(uploads, state)
	}
	return uploads, nil
}

func (s *RedisMultipartStorage) scanKeys(ctx context.Context, pattern string) ([]string, error) {
	if cluster, ok := s.client.(*goredis.ClusterClient); ok {
		var keys []string
		err := cluster.ForEachMaster(ctx, func(mCtx context.Context, shard *goredis.Client) error {
			shardKeys, serr := scanClientKeys(mCtx, shard, pattern)
			if serr != nil {
				return serr
			}
			keys = append(keys, shardKeys...)
			return nil
		})
		return keys, err
	}
	return scanClientKeys(ctx, s.client, pattern)
}

func scanClientKeys(ctx context.Context, sc goredis.Cmdable, pattern string) ([]string, error) {
	var (
		cursor uint64
		keys   []string
	)
	for {
		batch, next, err := sc.Scan(ctx, cursor, pattern, scanBatchSize).Result()
		if err != nil {
			return nil, err
		}
		keys = append(keys, batch...)
		cursor = next
		if cursor == 0 {
			break
		}
	}
	return keys, nil
}

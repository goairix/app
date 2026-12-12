package storage

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/goairix/fs/v2"
)

const defaultSignExpires = 15 * time.Minute

// Capabilities 描述当前存储实例支持的可选能力矩阵。
type Capabilities struct {
	MultipartUpload bool
	URLResolver     bool
	URLSigner       bool
	PostPolicy      bool
	MetadataUpdate  bool
	Tagging         bool
	BatchDelete     bool
	NativeFile      bool
}

// Option 配置 New 构造的 Storage 包装行为。
type Option func(*Storage)

// WithCDNDomain 设置默认对外访问及预签名替换使用的 CDN / 公网域名。
func WithCDNDomain(domain string) Option {
	return func(s *Storage) {
		s.cdnDomain = strings.TrimRight(strings.TrimSpace(domain), "/")
	}
}

// WithSignExpires 设置预签名 GET/PUT/POST 的默认有效期。
func WithSignExpires(expires time.Duration) Option {
	return func(s *Storage) {
		if expires > 0 {
			s.signExpires = expires
		}
	}
}

// WithAccessMode 记录驱动的访问模式语义。
func WithAccessMode(mode fs.AccessMode) Option {
	return func(s *Storage) {
		s.accessMode = mode
	}
}

// Storage 封装经可观测性装饰后的 fs.FS 及对外地址、预签名与能力探测。
// 调用方负责在应用关闭时调用 Close 释放底层资源。
type Storage struct {
	driver      fs.FS
	driverName  string
	cdnDomain   string
	signExpires time.Duration
	accessMode  fs.AccessMode
}

// New 使用给定的 fs.FS 构造 Storage 实例（常用于测试注入 memfs 或自定义驱动）。
func New(driverName string, fsys fs.FS, opts ...Option) *Storage {
	s := &Storage{
		driver:      fsys,
		driverName:  driverName,
		signExpires: defaultSignExpires,
		accessMode:  fs.Private,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// FS 返回底层 fs.FS 实例。
func (s *Storage) FS() fs.FS {
	return s.driver
}

// Driver 返回当前存储驱动名称。
func (s *Storage) Driver() string {
	return s.driverName
}

// CdnDomain 返回配置的 CDN 域名（不含尾随斜杠）。
func (s *Storage) CdnDomain() string {
	return s.cdnDomain
}

// AccessMode 返回当前存储驱动的访问模式。
func (s *Storage) AccessMode() fs.AccessMode {
	return s.accessMode
}

// SignExpires 返回默认预签名有效期。
func (s *Storage) SignExpires() time.Duration {
	if s.signExpires <= 0 {
		return defaultSignExpires
	}
	return s.signExpires
}

// Close 释放底层存储驱动持有的文件句柄与网络连接（幂等且并发安全）。
func (s *Storage) Close() error {
	if s == nil || s.driver == nil {
		return nil
	}
	return s.driver.Close()
}

// Sub 基于 fs.Sub 派生路径隔离的子视图。子视图复用底层连接池，其 Close 不关闭父实例。
func (s *Storage) Sub(subPath string) (*Storage, error) {
	subFS, err := fs.Sub(s.driver, subPath)
	if err != nil {
		return nil, err
	}
	return &Storage{
		driver:      subFS,
		driverName:  s.driverName,
		cdnDomain:   s.cdnDomain,
		signExpires: s.signExpires,
		accessMode:  s.accessMode,
	}, nil
}

// Capabilities 探测当前驱动支持的所有可选能力。
func (s *Storage) Capabilities() Capabilities {
	if s == nil || s.driver == nil {
		return Capabilities{}
	}
	_, mp := fs.AsMultipartUploader(s.driver)
	_, resolver := fs.AsURLResolver(s.driver)
	_, signer := fs.AsURLSigner(s.driver)
	_, postPolicy := fs.AsPostPolicySigner(s.driver)
	_, meta := fs.AsMetadataUpdater(s.driver)
	_, tagger := fs.AsTagger(s.driver)
	_, batch := fs.AsBatchDeleter(s.driver)
	_, native := fs.AsNativeFileFS(s.driver)
	return Capabilities{
		MultipartUpload: mp,
		URLResolver:     resolver,
		URLSigner:       signer,
		PostPolicy:      postPolicy,
		MetadataUpdate:  meta,
		Tagging:         tagger,
		BatchDelete:     batch,
		NativeFile:      native,
	}
}

// MultipartUploader 探测并返回分片上传能力接口。
func (s *Storage) MultipartUploader() (fs.MultipartUploader, bool) {
	if s == nil {
		return nil, false
	}
	return fs.AsMultipartUploader(s.driver)
}

// BatchDeleter 探测并返回批量删除能力接口。
func (s *Storage) BatchDeleter() (fs.BatchDeleter, bool) {
	if s == nil {
		return nil, false
	}
	return fs.AsBatchDeleter(s.driver)
}

// MetadataUpdater 探测并返回自定义元数据更新能力接口。
func (s *Storage) MetadataUpdater() (fs.MetadataUpdater, bool) {
	if s == nil {
		return nil, false
	}
	return fs.AsMetadataUpdater(s.driver)
}

// Tagger 探测并返回对象标签读写能力接口。
func (s *Storage) Tagger() (fs.Tagger, bool) {
	if s == nil {
		return nil, false
	}
	return fs.AsTagger(s.driver)
}

func (s *Storage) defaultURLOpts(extra []fs.URLOption) []fs.URLOption {
	opts := make([]fs.URLOption, 0, len(extra)+2)
	if s.signExpires > 0 {
		opts = append(opts, fs.WithExpires(s.signExpires))
	}
	if s.cdnDomain != "" {
		opts = append(opts, fs.WithCDNDomain(s.cdnDomain))
	}
	opts = append(opts, extra...)
	return opts
}

// URL 生成对象的访问地址（私有桶对象存储自动生成预签名下载链接；自动应用默认 CDN 域名和有效期）。
// 若底层驱动未实现 fs.URLResolver（如未配置 BaseURL 的本地存储），返回 fs.ErrUnsupported。
func (s *Storage) URL(ctx context.Context, path string, opts ...fs.URLOption) (string, error) {
	if s == nil || s.driver == nil {
		return "", fmt.Errorf("storage: nil driver: %w", fs.ErrUnsupported)
	}
	resolver, ok := fs.AsURLResolver(s.driver)
	if !ok {
		return "", fmt.Errorf("storage: driver %q does not support URL resolution: %w", s.driverName, fs.ErrUnsupported)
	}
	return resolver.URL(ctx, path, s.defaultURLOpts(opts)...)
}

// SignGetURL 生成对象的临时预签名下载 URL。
func (s *Storage) SignGetURL(ctx context.Context, path string, opts ...fs.URLOption) (string, error) {
	if s == nil || s.driver == nil {
		return "", fmt.Errorf("storage: nil driver: %w", fs.ErrUnsupported)
	}
	signer, ok := fs.AsURLSigner(s.driver)
	if !ok {
		return "", fmt.Errorf("storage: driver %q does not support URL signing: %w", s.driverName, fs.ErrUnsupported)
	}
	return signer.SignGetURL(ctx, path, s.defaultURLOpts(opts)...)
}

// SignPutURL 生成客户端直传对象的临时预签名 PUT URL。
func (s *Storage) SignPutURL(ctx context.Context, path string, opts ...fs.URLOption) (string, error) {
	if s == nil || s.driver == nil {
		return "", fmt.Errorf("storage: nil driver: %w", fs.ErrUnsupported)
	}
	signer, ok := fs.AsURLSigner(s.driver)
	if !ok {
		return "", fmt.Errorf("storage: driver %q does not support URL signing: %w", s.driverName, fs.ErrUnsupported)
	}
	return signer.SignPutURL(ctx, path, s.defaultURLOpts(opts)...)
}

// SignPostPolicy 生成浏览器/客户端 multipart/form-data 表单直传策略签名。
func (s *Storage) SignPostPolicy(
	ctx context.Context,
	path string,
	opts ...fs.PostPolicyOption,
) (*fs.PostPolicy, error) {
	if s == nil || s.driver == nil {
		return nil, fmt.Errorf("storage: nil driver: %w", fs.ErrUnsupported)
	}
	signer, ok := fs.AsPostPolicySigner(s.driver)
	if !ok {
		return nil, fmt.Errorf(
			"storage: driver %q does not support post policy signing: %w",
			s.driverName,
			fs.ErrUnsupported,
		)
	}
	merged := make([]fs.PostPolicyOption, 0, len(opts)+2)
	if s.signExpires > 0 {
		merged = append(merged, fs.WithExpires(s.signExpires))
	}
	if s.cdnDomain != "" {
		merged = append(merged, fs.WithCDNDomain(s.cdnDomain))
	}
	merged = append(merged, opts...)
	return signer.SignPostPolicy(ctx, path, merged...)
}

// ParsePath 将完整访问 URL 或相对路径规范化为不含 SubPath 与首尾斜杠的逻辑路径。
func (s *Storage) ParsePath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if !strings.Contains(trimmed, "://") {
		return fs.CleanPath(trimmed)
	}

	normalized := s.stripCDNPathPrefix(trimmed)
	if s != nil && s.driver != nil {
		if resolver, ok := fs.AsURLResolver(s.driver); ok {
			return resolver.ParsePath(normalized)
		}
	}

	parsed, err := url.Parse(normalized)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("storage: invalid url %q: %w", raw, fs.ErrInvalidArgument)
	}
	return fs.CleanPath(strings.TrimPrefix(parsed.Path, "/"))
}

// stripCDNPathPrefix 仅当 cdnDomain 带有路径前缀（如 https://cdn.example.com/static）且匹配时，
// 剥离该 CDN 路径前缀并保留标准 URL 结构，以便继续交由驱动 URLResolver.ParsePath 执行 SubPath 隔离校验。
func (s *Storage) stripCDNPathPrefix(rawURL string) string {
	if s == nil || s.cdnDomain == "" {
		return rawURL
	}
	cdn, err := url.Parse(s.cdnDomain)
	if err != nil || cdn.Scheme == "" || cdn.Host == "" {
		return rawURL
	}
	cdnPath := strings.Trim(cdn.Path, "/")
	if cdnPath == "" {
		return rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(u.Host, cdn.Host) {
		return rawURL
	}
	p := strings.TrimPrefix(u.Path, "/")
	switch {
	case p == cdnPath:
		u.Path = "/"
	case strings.HasPrefix(p, cdnPath+"/"):
		u.Path = "/" + strings.TrimPrefix(p, cdnPath+"/")
	default:
		return rawURL
	}
	return u.String()
}

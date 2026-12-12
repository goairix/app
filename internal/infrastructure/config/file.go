package config

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// ByteSize 字节大小类型。
type ByteSize int64

func (b ByteSize) String() string {
	switch {
	case b >= TB:
		return fmt.Sprintf("%.2fTB", float64(b)/float64(TB))
	case b >= GB:
		return fmt.Sprintf("%.2fGB", float64(b)/float64(GB))
	case b >= MB:
		return fmt.Sprintf("%.2fMB", float64(b)/float64(MB))
	case b >= KB:
		return fmt.Sprintf("%.2fKB", float64(b)/float64(KB))
	default:
		return fmt.Sprintf("%dB", b)
	}
}

func (b ByteSize) ToInt() int64 {
	return int64(b)
}

const (
	B ByteSize = 1 << (10 * iota)
	KB
	MB
	GB
	TB
)

// FileConfig 文件模块业务策略配置。
type FileConfig struct {
	Policy       FilePolicyConfig   `mapstructure:"policy"`
	DirectUpload DirectUploadConfig `mapstructure:"direct_upload"`
}

// FilePolicyConfig 各媒体类型上传策略配置。未配置项自动回退至默认值。
type FilePolicyConfig struct {
	Image      FileRuleConfig `mapstructure:"image"`
	Audio      FileRuleConfig `mapstructure:"audio"`
	Video      FileRuleConfig `mapstructure:"video"`
	Document   FileRuleConfig `mapstructure:"document"`
	Compressed FileRuleConfig `mapstructure:"compressed"`
}

// FileRuleConfig 单个媒体类型的允许扩展名和最大体积配置。
type FileRuleConfig struct {
	// AllowExts 允许上传的文件扩展名列表（不含前导点号，大小写不敏感）。
	AllowExts []string `mapstructure:"allow_exts"`
	// MaxSize 允许上传的最大文件体积（字节）；<= 0 时回退至默认值。
	MaxSize int64 `mapstructure:"max_size"`
}

// DirectUploadConfig 客户端直传配置。
type DirectUploadConfig struct {
	// TicketTTL 直传凭证与待确认会话的有效期；<= 0 时默认 15 分钟。
	TicketTTL time.Duration `mapstructure:"ticket_ttl"`
}

// EffectiveTicketTTL 返回有效的客户端直传凭证有效期。
func (c DirectUploadConfig) EffectiveTicketTTL() time.Duration {
	if c.TicketTTL <= 0 {
		return 15 * time.Minute
	}
	return c.TicketTTL
}

// DefaultFilePolicyConfig 返回默认的文件上传策略配置。
func DefaultFilePolicyConfig() FilePolicyConfig {
	return FilePolicyConfig{
		Image: FileRuleConfig{
			AllowExts: slices.Clone(AmsFileAllow.Image.AllowMimeType),
			MaxSize:   AmsFileAllow.Image.AllowCapacitySize.ToInt(),
		},
		Audio: FileRuleConfig{
			AllowExts: slices.Clone(AmsFileAllow.Audio.AllowMimeType),
			MaxSize:   AmsFileAllow.Audio.AllowCapacitySize.ToInt(),
		},
		Video: FileRuleConfig{
			AllowExts: slices.Clone(AmsFileAllow.Video.AllowMimeType),
			MaxSize:   AmsFileAllow.Video.AllowCapacitySize.ToInt(),
		},
		Document: FileRuleConfig{
			AllowExts: slices.Clone(AmsFileAllow.Document.AllowMimeType),
			MaxSize:   AmsFileAllow.Document.AllowCapacitySize.ToInt(),
		},
		Compressed: FileRuleConfig{
			AllowExts: slices.Clone(AmsFileAllow.Compressed.AllowMimeType),
			MaxSize:   AmsFileAllow.Compressed.AllowCapacitySize.ToInt(),
		},
	}
}

// EffectivePolicy 将配置项与默认策略合并，返回规范化后的只读策略副本。
func (c FileConfig) EffectivePolicy() FilePolicyConfig {
	defaults := DefaultFilePolicyConfig()
	return FilePolicyConfig{
		Image:      mergeFileRule(c.Policy.Image, defaults.Image),
		Audio:      mergeFileRule(c.Policy.Audio, defaults.Audio),
		Video:      mergeFileRule(c.Policy.Video, defaults.Video),
		Document:   mergeFileRule(c.Policy.Document, defaults.Document),
		Compressed: mergeFileRule(c.Policy.Compressed, defaults.Compressed),
	}
}

func mergeFileRule(custom, fallback FileRuleConfig) FileRuleConfig {
	out := FileRuleConfig{
		AllowExts: normalizeExts(fallback.AllowExts),
		MaxSize:   fallback.MaxSize,
	}
	if len(custom.AllowExts) > 0 {
		out.AllowExts = normalizeExts(custom.AllowExts)
	}
	if custom.MaxSize > 0 {
		out.MaxSize = custom.MaxSize
	}
	return out
}

func normalizeExts(exts []string) []string {
	out := make([]string, 0, len(exts))
	for _, ext := range exts {
		cleaned := strings.ToLower(strings.TrimLeft(strings.TrimSpace(ext), "."))
		if cleaned != "" {
			out = append(out, cleaned)
		}
	}
	return out
}

func fileBindEnv(d *viper.Viper) {
	_ = d.BindEnv("direct_upload.ticket_ttl", "FILE_DIRECT_UPLOAD_TICKET_TTL")
	d.SetDefault("direct_upload.ticket_ttl", 15*time.Minute)
}

type FileAllow struct {
	// 允许上传的文件类型
	AllowMimeType []string
	// 允许上传的文件容量大小(单位：字节)
	AllowCapacitySize ByteSize
}

// UserFileAllow 终端用户上传限制
var UserFileAllow = struct {
	Image FileAllow
	Audio FileAllow
	Video FileAllow
}{
	Image: FileAllow{
		AllowMimeType:     []string{"png", "jpg", "jpeg", "gif", "webp"},
		AllowCapacitySize: 5 * MB,
	},
	Audio: FileAllow{
		AllowMimeType:     []string{"mp3", "wav", "flac", "mid", "ogg", "m4a"},
		AllowCapacitySize: 20 * MB,
	},
	Video: FileAllow{
		AllowMimeType:     []string{"mp4", "mpg", "avi", "wmv", "mov", "flv", "rmvb", "3gp", "m4v", "mkv"},
		AllowCapacitySize: 100 * MB,
	},
}

// AmsFileAllow 管理端默认上传限制
var AmsFileAllow = struct {
	Image      FileAllow
	Audio      FileAllow
	Video      FileAllow
	Document   FileAllow
	Compressed FileAllow
}{
	Image: FileAllow{
		AllowMimeType:     []string{"png", "jpg", "jpeg", "gif", "bmp", "webp"},
		AllowCapacitySize: 5 * MB,
	},
	Audio: FileAllow{
		AllowMimeType:     []string{"mp3", "wav", "flac", "mid", "ogg", "m4a"},
		AllowCapacitySize: 20 * MB,
	},
	Video: FileAllow{
		AllowMimeType:     []string{"mp4", "mpg", "avi", "wmv", "mov", "flv", "rmvb", "3gp", "m4v", "mkv"},
		AllowCapacitySize: 2 * GB,
	},
	Document: FileAllow{
		AllowMimeType: []string{
			"pdf",
			"docx",
			"doc",
			"xlsx",
			"xls",
			"pptx",
			"ppt",
			"csv",
			"txt",
			"md",
			"markdown",
			"html",
		},
		AllowCapacitySize: 50 * MB,
	},
	Compressed: FileAllow{
		AllowMimeType:     []string{"zip", "rar", "tar", "tar.gz", "gz", "tgz", "tbz2", "tbz"},
		AllowCapacitySize: 500 * MB,
	},
}

// AnonymousFileAllow 匿名用户上传限制
var AnonymousFileAllow = struct {
	File FileAllow
}{
	File: FileAllow{
		AllowMimeType:     []string{"pdf", "doc", "docx", "ppt", "pptx", "xls", "xlsx"},
		AllowCapacitySize: 20 * MB,
	},
}

package storage

import (
	"fmt"
	"strings"

	"github.com/goairix/fs/v2"
)

// AccessMode 访问模式配置字符串。
type AccessMode string

const (
	// Private 私有读写访问模式。
	Private AccessMode = "private"
	// PublicRead 公共读访问模式。
	PublicRead AccessMode = "public-read"
)

// parseAccessMode 将配置字符串解析为 fs.AccessMode。
// 空值默认解析为 fs.Private；不支持的取值（包括已移除的 public-read-write）显式报错。
func parseAccessMode(raw string) (fs.AccessMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(Private):
		return fs.Private, nil
	case string(PublicRead):
		return fs.PublicRead, nil
	default:
		return fs.Private, fmt.Errorf("unsupported storage access_mode %q: %w", raw, fs.ErrInvalidArgument)
	}
}

// resolveEndpoint 按开关在公网端点与内网端点之间选择实际连接端点。
func resolveEndpoint(endpoint, internal string, useInternal bool) string {
	if useInternal && strings.TrimSpace(internal) != "" {
		return strings.TrimSpace(internal)
	}
	return strings.TrimSpace(endpoint)
}

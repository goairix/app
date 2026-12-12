package storage

import (
	"errors"
	"strings"

	"github.com/goairix/fs/v2"
)

// IsMultipartNotFound 报告错误是否仅表示分片上传会话已不存在（如重复取消或已被清理）。
// 缺失存储桶（NoSuchBucket）、网络故障或包含其他原因的复合错误均返回 false，以保留数据库记录待重试。
func IsMultipartNotFound(err error) bool {
	if err == nil {
		return false
	}
	return isMultipartNotFoundOnly(err)
}

func isMultipartNotFoundOnly(err error) bool {
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		errs := multi.Unwrap()
		if len(errs) == 0 {
			return false
		}
		for _, item := range errs {
			if !isMultipartNotFoundOnly(item) {
				return false
			}
		}
		return true
	}

	if !errors.Is(err, fs.ErrNotFound) {
		return false
	}
	msg := strings.ToLower(err.Error())
	return !strings.Contains(msg, "nosuchbucket")
}

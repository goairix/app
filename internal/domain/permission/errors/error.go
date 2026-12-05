package errors

import domainErrors "github.com/goairix/app/internal/domain/shared/errors"

// ErrAdminDisabled 表示管理员账号已被禁用。
var ErrAdminDisabled = domainErrors.NewPermissionError("PERMISSION_ADMIN_DISABLED", "管理员账号已被禁用", nil)

package http

import (
	"github.com/goairix/app/internal/interfaces/http/handler/file"
	"github.com/goairix/app/internal/interfaces/http/handler/passport"
)

// HandlerRegistry 控制器注册表
type HandlerRegistry struct {
	PassportHandler *passport.Handler
	UploaderHandler *file.UploaderHandler
}

// NewHandlerRegistry 汇总由 Wire 注入的 HTTP 控制器。
func NewHandlerRegistry(
	passportHandler *passport.Handler,
	uploaderHandler *file.UploaderHandler,
) *HandlerRegistry {
	return &HandlerRegistry{
		PassportHandler: passportHandler,
		UploaderHandler: uploaderHandler,
	}
}

package router

import (
	"github.com/gin-gonic/gin"
	"github.com/goairix/app/internal/interfaces/http"
	"github.com/goairix/app/internal/interfaces/http/handler/file"
	"github.com/goairix/app/internal/interfaces/http/handler/passport"
)

// RegisterRouter mounts the selected business routes alongside the HTTP health endpoint.
func RegisterRouter(engine *gin.Engine, registry *http.HandlerRegistry) {
	for _, mount := range registry.Routes {
		mount(engine)
	}
	engine.GET("health", func(c *gin.Context) { c.JSON(200, gin.H{"status": "ok"}) })
}

// Passport registers login and refresh under their existing API paths.
func Passport(handler *passport.Handler) func(*gin.Engine) {
	return func(engine *gin.Engine) {
		group := engine.Group("/v1/passport")
		group.POST("login", handler.Login)
		group.POST("refresh_token", handler.RefreshToken)
	}
}

// Upload registers the file upload API.
func Upload(handler *file.UploaderHandler) func(*gin.Engine) {
	return func(engine *gin.Engine) {
		group := engine.Group("/v1/file")
		group.POST("upload", handler.UploadFile)
		group.POST("upload/multipart/init", handler.InitMultipartUpload)
		group.POST("upload/multipart/part", handler.UploadPart)
		group.POST("upload/multipart/complete", handler.CompleteMultipartUpload)
		group.POST("upload/multipart/status", handler.MultipartUploadStatus)
	}
}

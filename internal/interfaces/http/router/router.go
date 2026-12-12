package router

import (
	"github.com/gin-gonic/gin"

	"github.com/goairix/app/internal/interfaces/http"
	"github.com/goairix/app/internal/interfaces/http/middleware"
)

const defaultJSONBodyLimit int64 = 2 << 20 // 2 MiB

// RegisterRouter 注册路由
func RegisterRouter(router *gin.Engine, registry *http.HandlerRegistry) {
	jsonLimit := middleware.BodyLimit(defaultJSONBodyLimit)
	api := router.Group("v1")
	{
		passport := api.Group("passport", jsonLimit)
		{
			passport.POST("login", registry.PassportHandler.Login)
			passport.POST("refresh_token", registry.PassportHandler.RefreshToken)
		}

		file := api.Group("file")
		{
			if registry.FileHandler != nil {
				file.GET("", registry.FileHandler.List)
				file.GET(":id", registry.FileHandler.Info)
				file.GET(":id/download", registry.FileHandler.Download)
				file.DELETE(":id", registry.FileHandler.Delete)
				file.POST("delete", jsonLimit, registry.FileHandler.BatchDelete)
			}
			if registry.UploaderHandler != nil {
				file.POST("upload", registry.UploaderHandler.UploadFile)
				file.POST("upload/multipart/init", jsonLimit, registry.UploaderHandler.InitMultipartUpload)
				file.POST("upload/multipart/part", registry.UploaderHandler.UploadPart)
				file.POST("upload/multipart/complete", jsonLimit, registry.UploaderHandler.CompleteMultipartUpload)
				file.POST("upload/multipart/abort", jsonLimit, registry.UploaderHandler.AbortMultipartUpload)
				file.POST("upload/multipart/status", jsonLimit, registry.UploaderHandler.MultipartUploadStatus)
				file.POST("upload/direct/init", jsonLimit, registry.UploaderHandler.InitDirectUpload)
				file.POST("upload/direct/confirm", jsonLimit, registry.UploaderHandler.ConfirmDirectUpload)
			}
		}
	}

	// 健康检查
	router.GET("health", func(c *gin.Context) {
		c.JSON(200, gin.H{
			"status": "ok",
		})
	})
}

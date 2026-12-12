package file

import (
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/goairix/app/internal/application/file/dto/command"
	"github.com/goairix/app/internal/application/file/service"
	fileModel "github.com/goairix/app/internal/domain/file/model"
	filePort "github.com/goairix/app/internal/domain/file/port"
	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/trace"
	fileReq "github.com/goairix/app/internal/interfaces/http/dto/request/file"
	"github.com/goairix/app/internal/interfaces/http/dto/response/api"
	"github.com/goairix/app/internal/interfaces/http/validator"
)

// UploaderHandler 文件上传控制器。
type UploaderHandler struct {
	baseTraceSpanName string
	uploaderService   service.UploaderApplicationService
	policy            filePort.FilePolicy
}

// NewUploaderHandler 创建文件上传控制器。
func NewUploaderHandler(
	uploaderService service.UploaderApplicationService,
	policy filePort.FilePolicy,
) *UploaderHandler {
	return &UploaderHandler{
		baseTraceSpanName: "interfaces.http.handler.file.UploaderHandler",
		uploaderService:   uploaderService,
		policy:            policy,
	}
}

const (
	// maxPartBytes is the largest accepted part payload. Form fields have a separate allowance.
	maxPartBytes int64 = 16 << 20
	formOverhead int64 = 1 << 20
)

func (c *UploaderHandler) maxFileBytes() int64 {
	if c.policy != nil {
		if limit := c.policy.MaxUploadSize(); limit > 0 {
			return limit
		}
	}
	defaults := config.DefaultFilePolicyConfig()
	return max(
		defaults.Image.MaxSize,
		defaults.Audio.MaxSize,
		defaults.Video.MaxSize,
		defaults.Document.MaxSize,
		defaults.Compressed.MaxSize,
	)
}

// uploadForm limits the stream before parsing any fields, including for chunked uploads.
// Callers must invoke the returned cleanup function so temporary files created by
// ParseMultipartForm are removed even when tracing middleware clones *http.Request.
func uploadForm(ctx *gin.Context, spanCtx context.Context, fileLimit int64) (*multipart.FileHeader, func()) {
	r := ctx.Request
	limit := fileLimit + formOverhead
	tooLarge := func() {
		ctx.JSON(http.StatusRequestEntityTooLarge, api.Fail(spanCtx, "上传请求过大", api.CodeFail))
	}
	cleanup := func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}
	if r.ContentLength > limit {
		tooLarge()
		return nil, func() {}
	}
	r.Body = http.MaxBytesReader(ctx.Writer, r.Body, limit)
	err := r.ParseMultipartForm(1 << 20)
	if err == nil && r.ContentLength < 0 {
		// Read the epilogue as well, so an early closing boundary cannot bypass the body cap.
		_, err = io.Copy(io.Discard, r.Body)
	}
	var sizeErr *http.MaxBytesError
	if errors.As(err, &sizeErr) || errors.Is(err, multipart.ErrMessageTooLarge) {
		cleanup()
		tooLarge()
		return nil, func() {}
	}
	if err != nil || r.MultipartForm == nil || len(r.MultipartForm.File["file"]) == 0 {
		cleanup()
		ctx.JSON(http.StatusOK, api.Fail(spanCtx, "文件上传失败", api.CodeFail))
		return nil, func() {}
	}
	header := r.MultipartForm.File["file"][0]
	if header.Size > fileLimit {
		cleanup()
		tooLarge()
		return nil, func() {}
	}
	return header, cleanup
}

// UploadFile 上传文件
func (c *UploaderHandler) UploadFile(ctx *gin.Context) {
	spanCtx, span := trace.Tracer().Start(ctx.Request.Context(), c.baseTraceSpanName+".UploadFile")
	defer span.End()

	header, cleanup := uploadForm(ctx, spanCtx, c.maxFileBytes())
	defer cleanup()
	if header == nil {
		return
	}

	src, err := header.Open()
	if err != nil {
		ctx.JSON(http.StatusOK, api.Fail(spanCtx, "文件读取失败", api.CodeFail))
		return
	}
	defer func() { _ = src.Close() }()

	file, err := c.uploaderService.UploadFile(spanCtx, command.UploadFileCommand{
		Filename:    header.Filename,
		Size:        header.Size,
		ContentType: header.Header.Get("Content-Type"),
		Body:        src,
	})
	if err != nil {
		ctx.JSON(http.StatusOK, api.Fail(spanCtx, err.Error(), api.CodeFail))
		return
	}

	ctx.JSON(http.StatusOK, api.Success(spanCtx, file))
}

// InitMultipartUpload 初始化分片上传
func (c *UploaderHandler) InitMultipartUpload(ctx *gin.Context) {
	spanCtx, span := trace.Tracer().Start(ctx.Request.Context(), c.baseTraceSpanName+".InitMultipartUpload")
	defer span.End()

	var req fileReq.InitMultipartUploadReq
	if !validator.BindJSON(ctx, spanCtx, &req) {
		return
	}

	res, err := c.uploaderService.InitMultipartUpload(spanCtx, req.Filename, req.FileSize)
	if err != nil {
		ctx.JSON(http.StatusOK, api.Fail(spanCtx, err.Error(), api.CodeFail))
		return
	}

	ctx.JSON(http.StatusOK, api.Success(spanCtx, res))
}

// UploadPart 上传分片
func (c *UploaderHandler) UploadPart(ctx *gin.Context) {
	spanCtx, span := trace.Tracer().Start(ctx.Request.Context(), c.baseTraceSpanName+".UploadPart")
	defer span.End()

	header, cleanup := uploadForm(ctx, spanCtx, maxPartBytes)
	defer cleanup()
	if header == nil {
		return
	}
	uploadID := ctx.PostForm("upload_id")
	filePath := ctx.PostForm("path")
	partNumberStr := ctx.PostForm("part_number")
	if uploadID == "" || filePath == "" || partNumberStr == "" {
		ctx.JSON(http.StatusOK, api.Fail(spanCtx, "参数不完整", api.CodeFail))
		return
	}

	partNumber, err := strconv.Atoi(partNumberStr)
	if err != nil || partNumber < 1 {
		ctx.JSON(http.StatusOK, api.Fail(spanCtx, "分片编号格式错误", api.CodeFail))
		return
	}

	src, err := header.Open()
	if err != nil {
		ctx.JSON(http.StatusOK, api.Fail(spanCtx, "文件分片读取失败", api.CodeFail))
		return
	}
	defer func() { _ = src.Close() }()

	res, err := c.uploaderService.UploadPart(spanCtx, command.UploadPartCommand{
		Path:       filePath,
		UploadID:   uploadID,
		PartNumber: partNumber,
		Size:       header.Size,
		Body:       src,
	})
	if err != nil {
		ctx.JSON(http.StatusOK, api.Fail(spanCtx, err.Error(), api.CodeFail))
		return
	}

	ctx.JSON(http.StatusOK, api.Success(spanCtx, res))
}

// CompleteMultipartUpload 完成分片上传
func (c *UploaderHandler) CompleteMultipartUpload(ctx *gin.Context) {
	spanCtx, span := trace.Tracer().Start(ctx.Request.Context(), c.baseTraceSpanName+".CompleteMultipartUpload")
	defer span.End()

	var req fileReq.CompleteMultipartUploadReq
	if !validator.BindJSON(ctx, spanCtx, &req) {
		return
	}

	file, err := c.uploaderService.CompleteMultipartUpload(
		spanCtx,
		req.UploadID,
		fileReq.PartList(req.Parts).ToAppDTO(),
	)
	if err != nil {
		ctx.JSON(http.StatusOK, api.Fail(spanCtx, err.Error(), api.CodeFail))
		return
	}

	ctx.JSON(http.StatusOK, api.Success(spanCtx, file))
}

// AbortMultipartUpload 主动取消分片上传
func (c *UploaderHandler) AbortMultipartUpload(ctx *gin.Context) {
	spanCtx, span := trace.Tracer().Start(ctx.Request.Context(), c.baseTraceSpanName+".AbortMultipartUpload")
	defer span.End()

	var req fileReq.AbortMultipartUploadReq
	if !validator.BindJSON(ctx, spanCtx, &req) {
		return
	}

	if err := c.uploaderService.AbortMultipartUpload(spanCtx, req.UploadID); err != nil {
		ctx.JSON(http.StatusOK, api.Fail(spanCtx, err.Error(), api.CodeFail))
		return
	}

	ctx.JSON(http.StatusOK, api.Success[any](spanCtx, nil))
}

// MultipartUploadStatus 查询分片上传状态
func (c *UploaderHandler) MultipartUploadStatus(ctx *gin.Context) {
	spanCtx, span := trace.Tracer().Start(ctx.Request.Context(), c.baseTraceSpanName+".MultipartUploadStatus")
	defer span.End()

	var req fileReq.MultipartUploadStatusReq
	if !validator.BindJSON(ctx, spanCtx, &req) {
		return
	}

	res, err := c.uploaderService.MultipartUploadStatus(spanCtx, req.UploadID)
	if err != nil {
		ctx.JSON(http.StatusOK, api.Fail(spanCtx, err.Error(), api.CodeFail))
		return
	}

	ctx.JSON(http.StatusOK, api.Success(spanCtx, res))
}

// InitDirectUpload 签发客户端直传凭证（PUT 预签名 / POST Policy 表单直传）
func (c *UploaderHandler) InitDirectUpload(ctx *gin.Context) {
	spanCtx, span := trace.Tracer().Start(ctx.Request.Context(), c.baseTraceSpanName+".InitDirectUpload")
	defer span.End()

	var req fileReq.InitDirectUploadReq
	if !validator.BindJSON(ctx, spanCtx, &req) {
		return
	}

	res, err := c.uploaderService.InitDirectUpload(spanCtx, command.InitDirectUploadCommand{
		Filename: req.Filename,
		FileSize: req.FileSize,
		Mode:     fileModel.DirectUploadMode(req.Mode),
	})
	if err != nil {
		ctx.JSON(http.StatusOK, api.Fail(spanCtx, err.Error(), api.CodeFail))
		return
	}

	ctx.JSON(http.StatusOK, api.Success(spanCtx, res))
}

// ConfirmDirectUpload 确认客户端直传结果并持久化文件记录
func (c *UploaderHandler) ConfirmDirectUpload(ctx *gin.Context) {
	spanCtx, span := trace.Tracer().Start(ctx.Request.Context(), c.baseTraceSpanName+".ConfirmDirectUpload")
	defer span.End()

	var req fileReq.ConfirmDirectUploadReq
	if !validator.BindJSON(ctx, spanCtx, &req) {
		return
	}

	res, err := c.uploaderService.ConfirmDirectUpload(spanCtx, req.TicketID)
	if err != nil {
		ctx.JSON(http.StatusOK, api.Fail(spanCtx, err.Error(), api.CodeFail))
		return
	}

	ctx.JSON(http.StatusOK, api.Success(spanCtx, res))
}

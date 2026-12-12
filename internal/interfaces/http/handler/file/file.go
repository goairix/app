package file

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/goairix/app/internal/application/file/dto/command"
	"github.com/goairix/app/internal/application/file/service"
	fileErrors "github.com/goairix/app/internal/domain/file/errors"
	fileModel "github.com/goairix/app/internal/domain/file/model"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/trace"
	fileReq "github.com/goairix/app/internal/interfaces/http/dto/request/file"
	"github.com/goairix/app/internal/interfaces/http/dto/response/api"
	"github.com/goairix/app/internal/interfaces/http/validator"
)

// FileHandler 文件管理与下载控制器。
type FileHandler struct {
	baseTraceSpanName string
	fileService       service.FileApplicationService
}

// NewFileHandler 创建文件管理控制器。
func NewFileHandler(fileService service.FileApplicationService) *FileHandler {
	return &FileHandler{
		baseTraceSpanName: "interfaces.http.handler.file.FileHandler",
		fileService:       fileService,
	}
}

// Info 获取单个文件详情（含纯逻辑路径 path 与解析后的访问 url）。
func (h *FileHandler) Info(ctx *gin.Context) {
	spanCtx, span := trace.Tracer().Start(ctx.Request.Context(), h.baseTraceSpanName+".Info")
	defer span.End()

	id := ctx.Param("id")
	res, err := h.fileService.FileInfo(spanCtx, id)
	if err != nil {
		if errors.Is(err, fileErrors.ErrFileNotFound) {
			ctx.JSON(http.StatusNotFound, api.Fail(spanCtx, err.Error(), api.CodeFail))
			return
		}
		ctx.JSON(http.StatusOK, api.Fail(spanCtx, err.Error(), api.CodeFail))
		return
	}

	ctx.JSON(http.StatusOK, api.Success(spanCtx, res))
}

// List 分页查询文件列表。
func (h *FileHandler) List(ctx *gin.Context) {
	spanCtx, span := trace.Tracer().Start(ctx.Request.Context(), h.baseTraceSpanName+".List")
	defer span.End()

	var req fileReq.FileListReq
	if err := ctx.ShouldBindQuery(&req); err != nil {
		ctx.JSON(http.StatusOK, api.Fail(spanCtx, "查询参数错误", api.CodeFail))
		return
	}

	res, err := h.fileService.List(spanCtx, command.FileListQuery{
		MediaType: req.MediaType,
		Keyword:   req.Keyword,
		OrderBy:   req.OrderBy,
		OrderType: req.OrderType,
		Page:      req.Page,
		PageSize:  req.PageSize,
	})
	if err != nil {
		ctx.JSON(http.StatusOK, api.Fail(spanCtx, err.Error(), api.CodeFail))
		return
	}

	ctx.JSON(http.StatusOK, api.Success(spanCtx, res))
}

// Delete 删除单个文件并联动清理存储对象。
func (h *FileHandler) Delete(ctx *gin.Context) {
	spanCtx, span := trace.Tracer().Start(ctx.Request.Context(), h.baseTraceSpanName+".Delete")
	defer span.End()

	id := ctx.Param("id")
	if err := h.fileService.Delete(spanCtx, id, nil); err != nil {
		if errors.Is(err, fileErrors.ErrFileNotFound) {
			ctx.JSON(http.StatusNotFound, api.Fail(spanCtx, err.Error(), api.CodeFail))
			return
		}
		ctx.JSON(http.StatusOK, api.Fail(spanCtx, err.Error(), api.CodeFail))
		return
	}

	ctx.JSON(http.StatusOK, api.Success[any](spanCtx, nil))
}

// BatchDelete 批量删除文件并联动批量清理存储对象。
func (h *FileHandler) BatchDelete(ctx *gin.Context) {
	spanCtx, span := trace.Tracer().Start(ctx.Request.Context(), h.baseTraceSpanName+".BatchDelete")
	defer span.End()

	var req fileReq.BatchDeleteFileReq
	if !validator.BindJSON(ctx, spanCtx, &req) {
		return
	}

	if err := h.fileService.Delete(spanCtx, "", req.IDs); err != nil {
		ctx.JSON(http.StatusOK, api.Fail(spanCtx, err.Error(), api.CodeFail))
		return
	}

	ctx.JSON(http.StatusOK, api.Success[any](spanCtx, nil))
}

// Download 受控流式下载文件，支持标准 HTTP Range 断点续传（206 Partial Content）。
func (h *FileHandler) Download(ctx *gin.Context) {
	spanCtx, span := trace.Tracer().Start(ctx.Request.Context(), h.baseTraceSpanName+".Download")
	defer span.End()

	id := ctx.Param("id")
	var byteRange *fileModel.ByteRange
	if rawRange := strings.TrimSpace(ctx.GetHeader("Range")); rawRange != "" {
		parsed, err := parseSingleByteRange(rawRange)
		if err != nil {
			ctx.Status(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		byteRange = parsed
	}

	dl, err := h.fileService.Download(spanCtx, id, byteRange)
	if err != nil {
		switch {
		case errors.Is(err, fileErrors.ErrFileNotFound):
			ctx.JSON(http.StatusNotFound, api.Fail(spanCtx, err.Error(), api.CodeFail))
		case errors.Is(err, fileErrors.ErrFileInvalidRange):
			var rangeErr *fileErrors.InvalidRangeError
			if errors.As(err, &rangeErr) {
				ctx.Header("Content-Range", fmt.Sprintf("bytes */%d", rangeErr.TotalSize))
			}
			ctx.Status(http.StatusRequestedRangeNotSatisfiable)
		default:
			ctx.JSON(http.StatusInternalServerError, api.Fail(spanCtx, err.Error(), api.CodeFail))
		}
		return
	}
	defer func() { _ = dl.Body.Close() }()

	contentType := dl.File.MimeType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	disposition := "attachment"
	if ctx.Query("inline") == "1" || ctx.Query("inline") == "true" {
		disposition = "inline"
	}

	headers := ctx.Writer.Header()
	headers.Set("Accept-Ranges", "bytes")
	headers.Set("Content-Type", contentType)
	headers.Set("Content-Disposition", formatContentDisposition(disposition, dl.File.Name))
	headers.Set("Content-Length", strconv.FormatInt(dl.ContentLength, 10))

	status := http.StatusOK
	if dl.IsPartial {
		status = http.StatusPartialContent
		end := dl.Offset + dl.ContentLength - 1
		if dl.ContentLength == 0 {
			end = dl.Offset
		}
		headers.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", dl.Offset, end, dl.TotalSize))
	}

	ctx.Status(status)
	_, _ = io.Copy(ctx.Writer, dl.Body)
}

// parseSingleByteRange 解析单个 HTTP bytes Range 头（支持 bytes=start-end、bytes=start- 与 bytes=-suffix）。
func parseSingleByteRange(header string) (*fileModel.ByteRange, error) {
	spec, ok := strings.CutPrefix(header, "bytes=")
	if !ok || spec == "" || strings.Contains(spec, ",") {
		return nil, fileErrors.ErrFileInvalidRange
	}
	startStr, endStr, ok := strings.Cut(spec, "-")
	if !ok {
		return nil, fileErrors.ErrFileInvalidRange
	}
	if startStr == "" {
		suffix, err := strconv.ParseInt(endStr, 10, 64)
		if err != nil || suffix <= 0 {
			return nil, fileErrors.ErrFileInvalidRange
		}
		return &fileModel.ByteRange{
			SuffixLength: suffix,
		}, nil
	}
	start, err := strconv.ParseInt(startStr, 10, 64)
	if err != nil || start < 0 {
		return nil, fileErrors.ErrFileInvalidRange
	}
	if endStr == "" {
		return &fileModel.ByteRange{
			Offset: start,
			Length: -1,
		}, nil
	}
	end, err := strconv.ParseInt(endStr, 10, 64)
	if err != nil || end < start {
		return nil, fileErrors.ErrFileInvalidRange
	}
	return &fileModel.ByteRange{
		Offset: start,
		Length: end - start + 1,
	}, nil
}

func formatContentDisposition(disposition, filename string) string {
	safe := strings.NewReplacer(`"`, "_", `\`, "_", "\r", "", "\n", "").Replace(filename)
	if safe == "" {
		safe = "download"
	}
	return fmt.Sprintf(`%s; filename="%s"; filename*=UTF-8''%s`, disposition, safe, url.PathEscape(filename))
}

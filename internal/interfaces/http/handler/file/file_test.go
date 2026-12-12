package file

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/goairix/app/internal/application/file/dto/command"
	"github.com/goairix/app/internal/application/file/dto/response"
	fileErrors "github.com/goairix/app/internal/domain/file/errors"
	fileModel "github.com/goairix/app/internal/domain/file/model"
	"github.com/goairix/app/internal/interfaces/http/dto/response/api"
)

type stubFileAppService struct {
	info     *response.FileResponse
	list     *response.FileListResponse
	content  string
	deleted  []string
	notFound bool
}

func (s *stubFileAppService) FileInfo(_ context.Context, _ string) (*response.FileResponse, error) {
	if s.notFound {
		return nil, fileErrors.ErrFileNotFound
	}
	return s.info, nil
}

func (s *stubFileAppService) List(_ context.Context, _ command.FileListQuery) (*response.FileListResponse, error) {
	return s.list, nil
}

func (s *stubFileAppService) Delete(_ context.Context, id string, ids []string) error {
	if s.notFound {
		return fileErrors.ErrFileNotFound
	}
	if id != "" {
		s.deleted = append(s.deleted, id)
	}
	s.deleted = append(s.deleted, ids...)
	return nil
}

func (s *stubFileAppService) Download(
	_ context.Context,
	_ string,
	byteRange *fileModel.ByteRange,
) (*response.FileDownloadResponse, error) {
	if s.notFound {
		return nil, fileErrors.ErrFileNotFound
	}
	total := int64(len(s.content))
	if byteRange == nil {
		return &response.FileDownloadResponse{
			File:          *s.info,
			Body:          io.NopCloser(strings.NewReader(s.content)),
			ContentLength: total,
			TotalSize:     total,
		}, nil
	}
	if total == 0 {
		return nil, &fileErrors.InvalidRangeError{TotalSize: 0}
	}
	var start, end int64
	if byteRange.SuffixLength > 0 {
		if byteRange.SuffixLength >= total {
			start = 0
		} else {
			start = total - byteRange.SuffixLength
		}
		end = total
	} else {
		if byteRange.Offset >= total {
			return nil, &fileErrors.InvalidRangeError{TotalSize: total}
		}
		start = byteRange.Offset
		end = start + byteRange.Length
		if byteRange.Length < 0 || end > total {
			end = total
		}
	}
	slice := s.content[start:end]
	return &response.FileDownloadResponse{
		File:          *s.info,
		Body:          io.NopCloser(strings.NewReader(slice)),
		ContentLength: int64(len(slice)),
		TotalSize:     total,
		Offset:        start,
		IsPartial:     true,
	}, nil
}

type stubUploaderAppService struct {
	aborted   string
	directReq command.InitDirectUploadCommand
	confirmed string
}

func (s *stubUploaderAppService) CleanupExpiredMultipartUploads(context.Context) error { return nil }

func (s *stubUploaderAppService) CleanupExpiredDirectUploads(context.Context) error { return nil }

func (s *stubUploaderAppService) UploadFile(context.Context, command.UploadFileCommand) (*response.FileResponse, error) {
	return &response.FileResponse{}, nil
}

func (s *stubUploaderAppService) InitMultipartUpload(
	context.Context,
	string,
	int64,
) (*response.InitMultipartUploadResponse, error) {
	return &response.InitMultipartUploadResponse{}, nil
}

func (s *stubUploaderAppService) UploadPart(context.Context, command.UploadPartCommand) (*response.Part, error) {
	return &response.Part{}, nil
}

func (s *stubUploaderAppService) CompleteMultipartUpload(
	context.Context,
	string,
	[]command.Part,
) (*response.FileResponse, error) {
	return &response.FileResponse{}, nil
}

func (s *stubUploaderAppService) AbortMultipartUpload(_ context.Context, uploadID string) error {
	s.aborted = uploadID
	return nil
}

func (s *stubUploaderAppService) MultipartUploadStatus(
	context.Context,
	string,
) (*response.MultipartUploadStatusResponse, error) {
	return &response.MultipartUploadStatusResponse{}, nil
}

func (s *stubUploaderAppService) InitDirectUpload(
	_ context.Context,
	cmd command.InitDirectUploadCommand,
) (*response.InitDirectUploadResponse, error) {
	s.directReq = cmd
	res := &response.InitDirectUploadResponse{
		TicketID:  "ticket-1",
		Path:      "resources/2026/12/12/a.png",
		Mode:      string(cmd.Mode),
		URL:       "https://oss.example/signed",
		Method:    http.MethodPut,
		ExpiresAt: time.Now().Add(15 * time.Minute),
	}
	if cmd.Mode == fileModel.DirectUploadModePost {
		res.Method = http.MethodPost
		res.Fields = map[string]string{
			"key":    res.Path,
			"policy": "encoded-policy",
		}
	}
	return res, nil
}

func (s *stubUploaderAppService) ConfirmDirectUpload(_ context.Context, ticketID string) (*response.FileResponse, error) {
	s.confirmed = ticketID
	return &response.FileResponse{
		ID:   uuid.New(),
		Name: "a.png",
		Path: "resources/2026/12/12/a.png",
		URL:  "https://cdn.example/resources/2026/12/12/a.png",
	}, nil
}

func TestFileHandlerManagementAndRangeDownload(t *testing.T) {
	gin.SetMode(gin.TestMode)
	fileID := uuid.New()
	stub := &stubFileAppService{
		info: &response.FileResponse{
			ID:       fileID,
			Name:     "hello.txt",
			Path:     "resources/hello.txt",
			URL:      "https://cdn.example/resources/hello.txt",
			Size:     11,
			MimeType: "text/plain",
		},
		list: &response.FileListResponse{
			Total: 1,
			Items: []response.FileResponse{{ID: fileID, Name: "hello.txt", Path: "resources/hello.txt"}},
		},
		content: "hello world",
	}
	h := NewFileHandler(stub)
	engine := gin.New()
	engine.GET("/v1/file", h.List)
	engine.GET("/v1/file/:id", h.Info)
	engine.GET("/v1/file/:id/download", h.Download)
	engine.DELETE("/v1/file/:id", h.Delete)
	engine.POST("/v1/file/delete", h.BatchDelete)

	// Info
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/file/"+fileID.String(), nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var infoResp api.Response[response.FileResponse]
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &infoResp))
	require.Equal(t, "resources/hello.txt", infoResp.Data.Path)
	require.Equal(t, "https://cdn.example/resources/hello.txt", infoResp.Data.URL)

	// Full download
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/file/"+fileID.String()+"/download", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "bytes", rec.Header().Get("Accept-Ranges"))
	require.Contains(t, rec.Header().Get("Content-Disposition"), "attachment;")
	require.Equal(t, "hello world", rec.Body.String())

	// Partial Range download (HTTP 206)
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/file/"+fileID.String()+"/download?inline=1", nil)
	req.Header.Set("Range", "bytes=6-10")
	engine.ServeHTTP(rec, req)
	require.Equal(t, http.StatusPartialContent, rec.Code)
	require.Equal(t, "bytes 6-10/11", rec.Header().Get("Content-Range"))
	require.Contains(t, rec.Header().Get("Content-Disposition"), "inline;")
	require.Equal(t, "world", rec.Body.String())

	// Suffix Range download (HTTP 206, bytes=-5)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/v1/file/"+fileID.String()+"/download", nil)
	req.Header.Set("Range", "bytes=-5")
	engine.ServeHTTP(rec, req)
	require.Equal(t, http.StatusPartialContent, rec.Code)
	require.Equal(t, "bytes 6-10/11", rec.Header().Get("Content-Range"))
	require.Equal(t, "world", rec.Body.String())

	// Invalid Range -> 416 with RFC 9110 Content-Range header
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/v1/file/"+fileID.String()+"/download", nil)
	req.Header.Set("Range", "bytes=100-200")
	engine.ServeHTTP(rec, req)
	require.Equal(t, http.StatusRequestedRangeNotSatisfiable, rec.Code)
	require.Equal(t, "bytes */11", rec.Header().Get("Content-Range"))

	// Empty file Range -> 416 with Content-Range: bytes */0
	stub.content = ""
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/v1/file/"+fileID.String()+"/download", nil)
	req.Header.Set("Range", "bytes=0-0")
	engine.ServeHTTP(rec, req)
	require.Equal(t, http.StatusRequestedRangeNotSatisfiable, rec.Code)
	require.Equal(t, "bytes */0", rec.Header().Get("Content-Range"))

	// Delete & BatchDelete
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/v1/file/"+fileID.String(), nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, []string{fileID.String()}, stub.deleted)
}

func TestUploaderHandlerAbortAndDirectUpload(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stub := &stubUploaderAppService{}
	h := NewUploaderHandler(stub, nil)
	engine := gin.New()
	engine.POST("/v1/file/upload/multipart/abort", h.AbortMultipartUpload)
	engine.POST("/v1/file/upload/direct/init", h.InitDirectUpload)
	engine.POST("/v1/file/upload/direct/confirm", h.ConfirmDirectUpload)

	// Abort
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/file/upload/multipart/abort", strings.NewReader(`{"upload_id":"u-1"}`))
	req.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "u-1", stub.aborted)

	// Direct init (PUT)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(
		http.MethodPost,
		"/v1/file/upload/direct/init",
		strings.NewReader(`{"filename":"a.png","file_size":1024,"mode":"put"}`),
	)
	req.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "a.png", stub.directReq.Filename)
	require.Equal(t, fileModel.DirectUploadModePut, stub.directReq.Mode)

	// Direct init (POST form policy)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(
		http.MethodPost,
		"/v1/file/upload/direct/init",
		strings.NewReader(`{"filename":"a.png","file_size":1024,"mode":"post"}`),
	)
	req.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var postResp api.Response[response.InitDirectUploadResponse]
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &postResp))
	require.Equal(t, http.MethodPost, postResp.Data.Method)
	require.Equal(t, "encoded-policy", postResp.Data.Fields["policy"])
	require.Equal(t, fileModel.DirectUploadModePost, stub.directReq.Mode)

	// Direct confirm
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(
		http.MethodPost,
		"/v1/file/upload/direct/confirm",
		strings.NewReader(`{"ticket_id":"ticket-1"}`),
	)
	req.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "ticket-1", stub.confirmed)
}

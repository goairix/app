package file

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestUploadBodyLimits(t *testing.T) {
	h := NewUploaderHandler(nil, nil)
	for _, tc := range []struct {
		name    string
		handler gin.HandlerFunc
		limit   int64
	}{
		{
			"file",
			h.UploadFile,
			(2 << 30) + (1 << 20),
		},
		{
			"part",
			h.UploadPart,
			(16 << 20) + (1 << 20),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := gin.New()
			engine.POST("/", tc.handler)
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("invalid"))
			req.ContentLength = tc.limit + 1
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
		})
	}
}

func TestPartBodyLimitOnChunkedForm(t *testing.T) {
	var prefix bytes.Buffer
	w := multipart.NewWriter(&prefix)
	_, err := w.CreateFormFile("file", "part")
	require.NoError(t, err)
	req := httptest.NewRequest(
		http.MethodPost,
		"/",
		io.MultiReader(&prefix, strings.NewReader(strings.Repeat("x", 18<<20))),
	)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.ContentLength = -1
	engine := gin.New()
	engine.POST("/", NewUploaderHandler(nil, nil).UploadPart)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
}

func TestUploadPartCleansTempFileEvenWhenRequestCloned(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("TMPDIR", tmpDir)

	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("file", "chunk.bin")
	require.NoError(t, err)
	// Exceed ParseMultipartForm's 1 MiB memory threshold so net/http spills to disk.
	_, err = part.Write(bytes.Repeat([]byte("a"), 2<<20))
	require.NoError(t, err)
	require.NoError(t, w.Close())

	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		// Mirror TraceHandler / otelhttp shallow-cloning *http.Request via WithContext.
		type ctxKey struct{}
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxKey{}, "traced"))
		c.Next()
	})
	engine.POST("/", NewUploaderHandler(nil, nil).UploadPart)

	req := httptest.NewRequest(http.MethodPost, "/", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	// UploadPart fails due to missing upload_id/path/part_number, but temp file must still be cleaned up.
	matches, err := filepath.Glob(filepath.Join(tmpDir, "multipart-*"))
	require.NoError(t, err)
	require.Empty(t, matches)
	entries, err := os.ReadDir(tmpDir)
	require.NoError(t, err)
	require.Empty(t, entries)
}

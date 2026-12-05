package file

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestUploadBodyLimits(t *testing.T) {
	h := NewUploaderHandler(nil)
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
	engine.POST("/", NewUploaderHandler(nil).UploadPart)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
}

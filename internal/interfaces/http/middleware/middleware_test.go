package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/goairix/app/internal/interfaces/http/validator"
)

func TestNormalizeHTTPMethod(t *testing.T) {
	for _, method := range []string{
		http.MethodGet,
		http.MethodHead,
		http.MethodPost,
		http.MethodPut,
		http.MethodPatch,
		http.MethodDelete,
		http.MethodConnect,
		http.MethodOptions,
		http.MethodTrace,
	} {
		require.Equal(t, method, normalizeHTTPMethod(method))
	}
	for _, unknown := range []string{"", "PROPFIND", "CUSTOM_SCAN_123", "get"} {
		require.Equal(t, "_OTHER", normalizeHTTPMethod(unknown))
	}
}

func TestBodyLimit(t *testing.T) {
	engine := gin.New()
	engine.Use(BodyLimit(16))
	engine.POST("/json", func(c *gin.Context) {
		var body map[string]any
		if !validator.BindJSON(c, c.Request.Context(), &body) {
			return
		}
		c.Status(http.StatusOK)
	})

	t.Run("within limit", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/json", strings.NewReader(`{"ok":true}`))
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
	})

	t.Run("exceeds content length", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/json", strings.NewReader(strings.Repeat("x", 32)))
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
		require.Contains(t, rec.Body.String(), "请求体过大")
	})

	t.Run("exceeds chunked stream", func(t *testing.T) {
		req := httptest.NewRequest(
			http.MethodPost,
			"/json",
			strings.NewReader(`{"x":"`+strings.Repeat("a", 32)+`"}`),
		)
		req.ContentLength = -1
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
		require.Contains(t, rec.Body.String(), "请求体过大")
	})
}

package service_test

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joho/godotenv"
	"github.com/stretchr/testify/require"

	"github.com/goairix/app/internal/application/file/dto/command"
	"github.com/goairix/app/internal/domain/file/model"
	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/storage"
)

func openLiveDirectUploadStorage(t *testing.T) *storage.Storage {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	require.NoError(t, err)

	// 从项目根目录加载 .env（仅填充未设置的环境变量，不覆盖外部显式传入的值）。
	_ = godotenv.Load(filepath.Join(root, ".env"))

	if os.Getenv("APP_TEST_DIRECT_UPLOAD") != "1" {
		t.Skip("set APP_TEST_DIRECT_UPLOAD=1 to run live direct upload integration test")
	}

	prevCfg := config.Current()
	t.Cleanup(func() { config.Publish(prevCfg) })

	t.Setenv("CONFIG_CENTER_TYPE", "static")
	t.Chdir(root)

	cfg, err := config.LoadConfig(filepath.Join(root, "configs", "config.yaml"))
	require.NoError(t, err)
	cfg.Monitor.Enabled = new(false)

	if cfg.Storage.Driver == "local" || cfg.Storage.Driver == "memory" {
		t.Skipf("storage driver %q does not support cloud direct upload", cfg.Storage.Driver)
	}

	st, err := storage.Open(cfg, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })
	t.Logf("testing live direct upload against driver=%q", st.Driver())
	return st
}

// TestLiveDirectUploadPostFormAndPut 针对真实对象存储验证表单直传（POST Policy）与预签名 PUT 直传全链路。
func TestLiveDirectUploadPostFormAndPut(t *testing.T) {
	st := openLiveDirectUploadStorage(t)
	stack := newTestFileStack(t, st)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	client := &http.Client{Timeout: 30 * time.Second}

	t.Run("post_form", func(t *testing.T) {
		const payload = "hello goairix fs v2 post form direct upload"
		cred, err := stack.uploadApp.InitDirectUpload(ctx, command.InitDirectUploadCommand{
			Filename: "live-post-form.txt",
			FileSize: int64(len(payload)),
			Mode:     model.DirectUploadModePost,
		})
		require.NoError(t, err)
		require.Equal(t, http.MethodPost, cred.Method)
		require.NotEmpty(t, cred.URL)
		require.NotEmpty(t, cred.Fields)
		t.Cleanup(func() {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cleanupCancel()
			_ = st.FS().Delete(cleanupCtx, cred.Path)
		})

		// 按 S3/OSS/OBS/COS/MinIO 规范构造真实 multipart/form-data 请求：所有签名字段置于 file 之前。
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		keys := make([]string, 0, len(cred.Fields))
		for k := range cred.Fields {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			require.NoError(t, writer.WriteField(k, cred.Fields[k]))
		}
		part, err := writer.CreateFormFile("file", "live-post-form.txt")
		require.NoError(t, err)
		_, err = io.WriteString(part, payload)
		require.NoError(t, err)
		require.NoError(t, writer.Close())

		req, err := http.NewRequestWithContext(ctx, cred.Method, cred.URL, &body)
		require.NoError(t, err)
		req.Header.Set("Content-Type", writer.FormDataContentType())

		resp, err := client.Do(req)
		require.NoError(t, err)
		respBody, readErr := io.ReadAll(resp.Body)
		require.NoError(t, resp.Body.Close())
		require.NoError(t, readErr)
		require.GreaterOrEqual(t, resp.StatusCode, 200, "unexpected POST upload status %d: %s", resp.StatusCode, string(respBody))
		require.Less(t, resp.StatusCode, 300, "unexpected POST upload status %d: %s", resp.StatusCode, string(respBody))

		// 服务端确认直传：Stat 核验真实大小 + 512B 嗅探 + 入库。
		confirmed, err := stack.uploadApp.ConfirmDirectUpload(ctx, cred.TicketID)
		require.NoError(t, err)
		require.Equal(t, cred.Path, confirmed.Path)
		require.Equal(t, uint64(len(payload)), confirmed.Size)
		require.NotEmpty(t, confirmed.URL)

		// 验证服务端生成的访问 URL（私有桶预签名 GET）可直接通过 HTTP 下载。
		getReq, err := http.NewRequestWithContext(ctx, http.MethodGet, confirmed.URL, nil)
		require.NoError(t, err)
		getResp, err := client.Do(getReq)
		require.NoError(t, err)
		getBody, err := io.ReadAll(getResp.Body)
		require.NoError(t, getResp.Body.Close())
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, getResp.StatusCode)
		require.Equal(t, payload, string(getBody))

		// 回读整文件与 ByteRange 校验。
		dl, err := stack.fileApp.Download(ctx, confirmed.ID.String(), nil)
		require.NoError(t, err)
		got, err := io.ReadAll(dl.Body)
		require.NoError(t, dl.Body.Close())
		require.NoError(t, err)
		require.Equal(t, payload, string(got))

		rangeDL, err := stack.fileApp.Download(ctx, confirmed.ID.String(), &model.ByteRange{Offset: 6, Length: 7})
		require.NoError(t, err)
		gotRange, err := io.ReadAll(rangeDL.Body)
		require.NoError(t, rangeDL.Body.Close())
		require.NoError(t, err)
		require.Equal(t, "goairix", string(gotRange))

		// 删除记录并验证物理对象同步清理。
		require.NoError(t, stack.fileApp.Delete(ctx, confirmed.ID.String(), nil))
		exists, err := st.FS().Exists(ctx, cred.Path)
		require.NoError(t, err)
		require.False(t, exists)
	})

	t.Run("put_presigned", func(t *testing.T) {
		const payload = "hello goairix fs v2 put presigned direct upload"
		cred, err := stack.uploadApp.InitDirectUpload(ctx, command.InitDirectUploadCommand{
			Filename: "live-put-direct.txt",
			FileSize: int64(len(payload)),
			Mode:     model.DirectUploadModePut,
		})
		require.NoError(t, err)
		require.Equal(t, http.MethodPut, cred.Method)
		require.NotEmpty(t, cred.URL)
		t.Cleanup(func() {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cleanupCancel()
			_ = st.FS().Delete(cleanupCtx, cred.Path)
		})

		req, err := http.NewRequestWithContext(ctx, cred.Method, cred.URL, strings.NewReader(payload))
		require.NoError(t, err)
		req.ContentLength = int64(len(payload))
		for k, v := range cred.Headers {
			req.Header.Set(k, v)
		}

		resp, err := client.Do(req)
		require.NoError(t, err)
		respBody, readErr := io.ReadAll(resp.Body)
		require.NoError(t, resp.Body.Close())
		require.NoError(t, readErr)
		require.GreaterOrEqual(t, resp.StatusCode, 200, "unexpected PUT upload status %d: %s", resp.StatusCode, string(respBody))
		require.Less(t, resp.StatusCode, 300, "unexpected PUT upload status %d: %s", resp.StatusCode, string(respBody))

		confirmed, err := stack.uploadApp.ConfirmDirectUpload(ctx, cred.TicketID)
		require.NoError(t, err)
		require.Equal(t, cred.Path, confirmed.Path)
		require.Equal(t, uint64(len(payload)), confirmed.Size)

		dl, err := stack.fileApp.Download(ctx, confirmed.ID.String(), nil)
		require.NoError(t, err)
		got, err := io.ReadAll(dl.Body)
		require.NoError(t, dl.Body.Close())
		require.NoError(t, err)
		require.Equal(t, payload, string(got))

		require.NoError(t, stack.fileApp.Delete(ctx, confirmed.ID.String(), nil))
		exists, err := st.FS().Exists(ctx, cred.Path)
		require.NoError(t, err)
		require.False(t, exists)
	})

	t.Run("post_form_policy_rejects_oversized_payload", func(t *testing.T) {
		cred, err := stack.uploadApp.InitDirectUpload(ctx, command.InitDirectUploadCommand{
			Filename: "small-limit.txt",
			FileSize: 10,
			Mode:     model.DirectUploadModePost,
		})
		require.NoError(t, err)
		t.Cleanup(func() {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cleanupCancel()
			_ = st.FS().Delete(cleanupCtx, cred.Path)
		})

		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		keys := make([]string, 0, len(cred.Fields))
		for k := range cred.Fields {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			require.NoError(t, writer.WriteField(k, cred.Fields[k]))
		}
		part, err := writer.CreateFormFile("file", "small-limit.txt")
		require.NoError(t, err)
		_, err = io.WriteString(part, strings.Repeat("x", 64))
		require.NoError(t, err)
		require.NoError(t, writer.Close())

		req, err := http.NewRequestWithContext(ctx, cred.Method, cred.URL, &body)
		require.NoError(t, err)
		req.Header.Set("Content-Type", writer.FormDataContentType())

		resp, err := client.Do(req)
		require.NoError(t, err)
		_, _ = io.Copy(io.Discard, resp.Body)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	})
}

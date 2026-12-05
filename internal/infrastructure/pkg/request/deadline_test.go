package request

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestNewRequestPreservesParentDeadlineAndCancellation(t *testing.T) {
	parent, stop := context.WithTimeout(t.Context(), time.Minute)
	defer stop()
	options := &requestOption{
		ctx:     parent,
		timeout: time.Hour,
	}
	req, cancel, err := options.newRequest(http.MethodGet, "http://example.test", nil)
	require.NoError(t, err)
	defer cancel()
	want, _ := parent.Deadline()
	got, ok := req.Context().Deadline()
	require.True(t, ok)
	require.Equal(t, want, got)
	stop()
	require.ErrorIs(t, req.Context().Err(), context.Canceled)
}

func TestCancelDuringStreamRead(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "first\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	_, err := StreamRequest(srv.URL, http.MethodGet, nil, func([]byte) error {
		cancel()
		return nil
	}, WithContext(ctx), WithTimeout(10*time.Second))
	require.ErrorIs(t, err, context.Canceled)
}

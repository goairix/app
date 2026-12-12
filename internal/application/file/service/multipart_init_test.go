package service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/goairix/app/internal/application/file/service"
	"github.com/goairix/app/internal/domain/file/model"
	"github.com/goairix/app/internal/domain/file/port"
	"github.com/goairix/app/internal/domain/file/repository"
	fileService "github.com/goairix/app/internal/domain/file/service"
)

type interruptedInit struct {
	fileService.UploaderDomainService
	repository.UploaderRepository
	cancel context.CancelFunc
}

func (i interruptedInit) InitMultipartUpload(
	_ context.Context,
	filename string,
	size int64,
) (*model.MultipartUpload, error) {
	return model.NewMultipartUpload(filename, "file-path", uint64(size), "text/plain", ".txt", "upload-id"), nil
}

func (i interruptedInit) CreateMultipartUpload(ctx context.Context, _ *model.MultipartUpload) error {
	i.cancel()
	return ctx.Err()
}

type abortProbe struct {
	port.FileStorage
	abort func(context.Context, string, string) error
}

func (p abortProbe) AbortMultipartUpload(ctx context.Context, path, id string) error {
	return p.abort(ctx, path, id)
}

func TestInterruptedMultipartInitAttemptsBoundedCleanup(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	init := interruptedInit{cancel: cancel}
	storageErr := errors.New("storage unavailable")
	storage := abortProbe{abort: func(cleanup context.Context, path, id string) error {
		require.NoError(t, cleanup.Err())
		_, bounded := cleanup.Deadline()
		require.True(t, bounded)
		require.Equal(t, "file-path", path)
		require.Equal(t, "upload-id", id)
		return storageErr
	}}
	app := service.NewUploaderApplicationService(
		init,
		nil,
		nil,
		nil,
		init,
		nil,
		storage,
		nil,
		nil,
	)
	_, err := app.InitMultipartUpload(ctx, "file.txt", 1)
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorIs(t, err, storageErr)
}

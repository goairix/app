package di

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/goairix/app/internal/application/file/service"
	filerepo "github.com/goairix/app/internal/infrastructure/persistence/repository/file"
)

type blockedSweep struct {
	service.UploaderApplicationService
	started chan struct{}
	stopped chan struct{}
}

func (s *blockedSweep) CleanupExpiredMultipartUploads(ctx context.Context) error {
	close(s.started)
	<-ctx.Done()
	close(s.stopped)
	return ctx.Err()
}

func TestMultipartCleanupStopsBeforeStorageCloses(t *testing.T) {
	owner := &lifetime{}
	s := &blockedSweep{
		started: make(chan struct{}),
		stopped: make(chan struct{}),
	}
	owner.own(func() error {
		select {
		case <-s.stopped:
		default:
			t.Error("storage closed before multipart cleanup stopped")
		}
		return nil
	})
	owner.startMultipartCleanup(t.Context(), s, zap.NewNop())
	select {
	case <-s.started:
	case <-time.After(5 * time.Second):
		t.Fatal("startup did not run the initial sweep")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	require.NoError(t, owner.closeOwned(ctx))
}

// A sweep on a second connection must skip the row while a request owns its storage work.
func TestMultipartSweepSkipsActiveTransaction(t *testing.T) {
	cfg := loadAssemblyConfig(t, migrationDatabase(t, false))
	app, err := assemble(t.Context(), cfg, nil)
	require.NoError(t, err)
	defer func() { require.NoError(t, app.CloseResources(t.Context())) }()
	ctx := t.Context()
	db := app.TxManager.GetTx(ctx)
	require.NoError(t, db.Exec(`INSERT INTO files_multipart_uploads
	(id, upload_id, path, status, created_at, updated_at, expires_at) VALUES
	(gen_random_uuid(),'leased','doc',1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`).Error)
	repo := filerepo.NewUploaderRepository(app.TxManager)
	err = app.TxManager.Transaction(ctx, func(held context.Context) error {
		upload, err := repo.LockPendingMultipartUpload(held, "leased", false)
		require.NoError(t, err)
		require.NotNil(t, upload)
		probe, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		return app.TxManager.Transaction(probe, func(second context.Context) error {
			candidate, err := repo.LockPendingMultipartUpload(second, "leased", true)
			require.NoError(t, err)
			require.Nil(t, candidate)
			return nil
		})
	})
	require.NoError(t, err)
}

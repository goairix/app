package service_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/goairix/fs/v2/driver/local"
	"github.com/goairix/fs/v2/memfs"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/goairix/app/internal/application/file/dto/command"
	"github.com/goairix/app/internal/application/file/service"
	fileErrors "github.com/goairix/app/internal/domain/file/errors"
	fileEvent "github.com/goairix/app/internal/domain/file/event"
	"github.com/goairix/app/internal/domain/file/model"
	"github.com/goairix/app/internal/domain/file/repository"
	domainService "github.com/goairix/app/internal/domain/file/service"
	domainEvent "github.com/goairix/app/internal/domain/shared/event"
	fileAdapter "github.com/goairix/app/internal/infrastructure/adapter/file"
	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/storage"
)

type noopTxManager struct{}

func (noopTxManager) Transaction(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

type captureEventPublisher struct {
	mu     sync.Mutex
	events []domainEvent.DomainEvent[any]
}

func (p *captureEventPublisher) Publish(_ context.Context, evt domainEvent.DomainEvent[any]) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, evt)
	return nil
}

func (p *captureEventPublisher) PublishBatch(ctx context.Context, evts []domainEvent.DomainEvent[any]) error {
	for _, evt := range evts {
		if err := p.Publish(ctx, evt); err != nil {
			return err
		}
	}
	return nil
}

type memFileRepo struct {
	mu      sync.Mutex
	files   map[uuid.UUID]model.File
	saveErr error
}

func newMemFileRepo() *memFileRepo {
	return &memFileRepo{files: make(map[uuid.UUID]model.File)}
}

func (r *memFileRepo) FindList(_ context.Context, q repository.FileQuery) ([]model.File, int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]model.File, 0, len(r.files))
	for _, f := range r.files {
		if q.MediaType > 0 && f.MediaType != q.MediaType {
			continue
		}
		if q.Keyword != "" && !strings.Contains(f.Name.String(), q.Keyword) {
			continue
		}
		out = append(out, f)
	}
	return out, int64(len(out)), nil
}

func (r *memFileRepo) FindByID(_ context.Context, id uuid.UUID) (*model.File, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f, ok := r.files[id]
	if !ok {
		return nil, nil
	}
	cp := f
	return &cp, nil
}

func (r *memFileRepo) FindListByIds(_ context.Context, ids []uuid.UUID) ([]model.File, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]model.File, 0, len(ids))
	for _, id := range ids {
		if f, ok := r.files[id]; ok {
			out = append(out, f)
		}
	}
	return out, nil
}

func (r *memFileRepo) Save(_ context.Context, f *model.File) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.saveErr != nil {
		return r.saveErr
	}
	if f.ID == uuid.Nil {
		f.ID = uuid.New()
		f.CreatedAt = time.Now()
	}
	r.files[f.ID] = *f
	return nil
}

func (r *memFileRepo) Delete(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.files, id)
	return nil
}

func (r *memFileRepo) BatchDelete(_ context.Context, ids []uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, id := range ids {
		delete(r.files, id)
	}
	return nil
}

func (r *memFileRepo) CheckFileNameExists(_ context.Context, _ string, _ uuid.UUID) (bool, error) {
	return false, nil
}

type memUploadRepo struct {
	mu        sync.Mutex
	multipart map[string]*model.MultipartUpload
	direct    map[string]*model.DirectUpload
}

func newMemUploadRepo() *memUploadRepo {
	return &memUploadRepo{
		multipart: make(map[string]*model.MultipartUpload),
		direct:    make(map[string]*model.DirectUpload),
	}
}

func (r *memUploadRepo) CreateMultipartUpload(_ context.Context, mu *model.MultipartUpload) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *mu
	r.multipart[mu.UploadID] = &cp
	return nil
}

func (r *memUploadRepo) FindPendingMultipartUpload(_ context.Context, id string) (*model.MultipartUpload, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	mu, ok := r.multipart[id]
	if !ok || mu.Status != model.MultipartPending {
		return nil, nil
	}
	cp := *mu
	return &cp, nil
}

func (r *memUploadRepo) LockPendingMultipartUpload(
	ctx context.Context,
	id string,
	_ bool,
) (*model.MultipartUpload, error) {
	return r.FindPendingMultipartUpload(ctx, id)
}

func (r *memUploadRepo) CleanupCandidates(_ context.Context, now time.Time, after string, limit int) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ids := make([]string, 0)
	for id, mu := range r.multipart {
		if mu.Status == model.MultipartPending && (mu.ExpiresAt == nil || !now.Before(*mu.ExpiresAt)) && id > after {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	if len(ids) > limit {
		ids = ids[:limit]
	}
	return ids, nil
}

func (r *memUploadRepo) SaveMultipartUploadState(_ context.Context, mu *model.MultipartUpload) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *mu
	r.multipart[mu.UploadID] = &cp
	return nil
}

func (r *memUploadRepo) DeleteMultipartUpload(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.multipart, id)
	return nil
}

func (r *memUploadRepo) CreateDirectUpload(_ context.Context, du *model.DirectUpload) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *du
	r.direct[du.TicketID] = &cp
	return nil
}

func (r *memUploadRepo) LockPendingDirectUpload(
	_ context.Context,
	ticketID string,
	_ bool,
) (*model.DirectUpload, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	du, ok := r.direct[ticketID]
	if !ok || du.Status != model.DirectUploadPending {
		return nil, nil
	}
	cp := *du
	return &cp, nil
}

func (r *memUploadRepo) CleanupDirectUploadCandidates(
	_ context.Context,
	now time.Time,
	after string,
	limit int,
) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ids := make([]string, 0)
	for id, du := range r.direct {
		if du.Status == model.DirectUploadPending && !now.Before(du.ExpiresAt) && id > after {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	if len(ids) > limit {
		ids = ids[:limit]
	}
	return ids, nil
}

func (r *memUploadRepo) SaveDirectUploadState(_ context.Context, du *model.DirectUpload) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *du
	r.direct[du.TicketID] = &cp
	return nil
}

func (r *memUploadRepo) DeleteDirectUpload(_ context.Context, ticketID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.direct, ticketID)
	return nil
}

type testFileStack struct {
	fileApp    service.FileApplicationService
	uploadApp  service.UploaderApplicationService
	fileRepo   *memFileRepo
	uploadRepo *memUploadRepo
	events     *captureEventPublisher
}

func newTestFileStack(t *testing.T, st *storage.Storage) testFileStack {
	t.Helper()
	fileRepo := newMemFileRepo()
	uploadRepo := newMemUploadRepo()
	events := &captureEventPublisher{}
	adapter := fileAdapter.NewFileStorageAdapter(st)
	policy := fileAdapter.NewFilePolicyAdapter()
	tx := noopTxManager{}

	fileDomain := domainService.NewFileDomainService(fileRepo)
	uploadDomain := domainService.NewUploaderDomainService(fileRepo, adapter, policy)

	fileApp := service.NewFileApplicationService(fileDomain, tx, adapter)
	uploadApp := service.NewUploaderApplicationService(
		uploadDomain,
		events,
		tx,
		fileRepo,
		uploadRepo,
		uploadRepo,
		adapter,
		adapter,
		policy,
	)
	return testFileStack{
		fileApp:    fileApp,
		uploadApp:  uploadApp,
		fileRepo:   fileRepo,
		uploadRepo: uploadRepo,
		events:     events,
	}
}

func TestUploadPathURLSeparationSniffingAndCompensation(t *testing.T) {
	prevCfg := config.Current()
	config.Publish(&config.Config{})
	t.Cleanup(func() { config.Publish(prevCfg) })

	st := storage.New("memory", memfs.New(memfs.WithBaseURL("https://cdn.example.com")),
		storage.WithCDNDomain("https://cdn.example.com"),
	)
	t.Cleanup(func() { require.NoError(t, st.Close()) })

	stack := newTestFileStack(t, st)
	fileApp, uploadApp, fileRepo, events := stack.fileApp, stack.uploadApp, stack.fileRepo, stack.events
	ctx := t.Context()

	// 1. Valid CSV upload verifies Path/URL separation and event logical path.
	res, err := uploadApp.UploadFile(ctx, command.UploadFileCommand{
		Filename: "report.csv",
		Size:     11,
		Body:     strings.NewReader("id,name\n1,a"),
	})
	require.NoError(t, err)
	require.False(t, strings.HasPrefix(res.Path, "http"))
	require.Equal(t, "https://cdn.example.com/"+res.Path, res.URL)
	require.NotEmpty(t, res.NameIndex)
	require.Equal(t, uint8(1), res.Status)

	stored, err := fileRepo.FindByID(ctx, res.ID)
	require.NoError(t, err)
	require.Equal(t, res.Path, stored.Path)

	require.Len(t, events.events, 1)
	payload, ok := events.events[0].Payload.(fileEvent.FileUploaded)
	require.True(t, ok)
	require.Equal(t, res.Path, payload.FilePath)

	// 2. HTML disguised as PNG is blocked by content sniffing; negative size is rejected.
	_, err = uploadApp.UploadFile(ctx, command.UploadFileCommand{
		Filename: "evil.png",
		Size:     37,
		Body:     strings.NewReader("<html><script>alert(1)</script></html>"),
	})
	require.ErrorIs(t, err, fileErrors.ErrFileInvalidType)

	_, err = uploadApp.UploadFile(ctx, command.UploadFileCommand{
		Filename: "neg.txt",
		Size:     -1,
		Body:     strings.NewReader("x"),
	})
	require.ErrorIs(t, err, fileErrors.ErrFileUploadFailed)

	// 3. DB save failure compensates by deleting the uploaded storage object.
	fileRepo.saveErr = errors.New("db down")
	_, err = uploadApp.UploadFile(ctx, command.UploadFileCommand{
		Filename: "orphan.txt",
		Size:     6,
		Body:     strings.NewReader("orphan"),
	})
	require.ErrorIs(t, err, fileErrors.ErrFileRecordSaveFailed)
	fileRepo.saveErr = nil

	listed, err := st.FS().List(ctx, "")
	require.NoError(t, err)
	// Only the first valid file's top-level directory ("resources") should exist with 1 object.
	require.Len(t, listed.Items, 1)

	// 4. Download full, partial range, suffix range, 0-byte range 416, then delete removes both DB and storage.
	dl, err := fileApp.Download(ctx, res.ID.String(), &model.ByteRange{Offset: 3, Length: 4})
	require.NoError(t, err)
	chunk, err := io.ReadAll(dl.Body)
	require.NoError(t, dl.Body.Close())
	require.NoError(t, err)
	require.True(t, dl.IsPartial)
	require.Equal(t, int64(4), dl.ContentLength)
	require.Equal(t, int64(11), dl.TotalSize)
	require.Equal(t, "name", string(chunk))

	suffixDL, err := fileApp.Download(ctx, res.ID.String(), &model.ByteRange{SuffixLength: 3})
	require.NoError(t, err)
	suffixChunk, err := io.ReadAll(suffixDL.Body)
	require.NoError(t, suffixDL.Body.Close())
	require.NoError(t, err)
	require.Equal(t, int64(8), suffixDL.Offset)
	require.Equal(t, "1,a", string(suffixChunk))

	emptyRes, err := uploadApp.UploadFile(ctx, command.UploadFileCommand{
		Filename: "empty.txt",
		Size:     0,
		Body:     strings.NewReader(""),
	})
	require.NoError(t, err)
	_, err = fileApp.Download(ctx, emptyRes.ID.String(), &model.ByteRange{Offset: 0, Length: 1})
	var rangeErr *fileErrors.InvalidRangeError
	require.ErrorAs(t, err, &rangeErr)
	require.Zero(t, rangeErr.TotalSize)
	require.NoError(t, fileApp.Delete(ctx, emptyRes.ID.String(), nil))

	require.NoError(t, fileApp.Delete(ctx, res.ID.String(), nil))
	exists, err := st.FS().Exists(ctx, res.Path)
	require.NoError(t, err)
	require.False(t, exists)

	_, err = fileApp.FileInfo(ctx, res.ID.String())
	require.ErrorIs(t, err, fileErrors.ErrFileNotFound)
}

func TestMultipartConcurrentUploadRealSizeAndAbort(t *testing.T) {
	st := storage.New("memory", memfs.New(memfs.WithBaseURL("https://cdn.example.com")),
		storage.WithCDNDomain("https://cdn.example.com"),
	)
	t.Cleanup(func() { require.NoError(t, st.Close()) })

	uploadApp := newTestFileStack(t, st).uploadApp
	ctx := t.Context()

	initRes, err := uploadApp.InitMultipartUpload(ctx, "archive.txt", 10)
	require.NoError(t, err)
	require.False(t, strings.HasPrefix(initRes.Path, "http"))
	require.Equal(t, "https://cdn.example.com/"+initRes.Path, initRes.URL)

	// Upload two parts concurrently outside DB row locks.
	var wg sync.WaitGroup
	parts := make([]command.Part, 2)
	errs := make([]error, 2)
	inputs := []struct {
		num  int
		data string
	}{
		{1, "hello"},
		{2, "world"},
	}
	for i, in := range inputs {
		wg.Add(1)
		go func(idx int, partNum int, data string) {
			defer wg.Done()
			p, uerr := uploadApp.UploadPart(ctx, command.UploadPartCommand{
				Path:       initRes.Path,
				UploadID:   initRes.UploadId,
				PartNumber: partNum,
				Size:       int64(len(data)),
				Body:       strings.NewReader(data),
			})
			errs[idx] = uerr
			if p != nil {
				parts[idx] = command.Part{
					PartNumber: p.PartNumber,
					ETag:       p.ETag,
					Size:       999999, // Deliberately forged client size; server must ignore it.
				}
			}
		}(i, in.num, in.data)
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])

	done, err := uploadApp.CompleteMultipartUpload(ctx, initRes.UploadId, parts)
	require.NoError(t, err)
	require.Equal(t, uint64(10), done.Size)
	require.Equal(t, initRes.Path, done.Path)

	// Explicit abort flow.
	abortedInit, err := uploadApp.InitMultipartUpload(ctx, "cancel.txt", 5)
	require.NoError(t, err)
	require.NoError(t, uploadApp.AbortMultipartUpload(ctx, abortedInit.UploadId))
	_, err = uploadApp.MultipartUploadStatus(ctx, abortedInit.UploadId)
	require.Error(t, err)
}

func TestDirectUploadPutPostAndUnsupportedLocal(t *testing.T) {
	ctx := t.Context()

	// 1. Memory driver supports both PUT and POST direct uploads.
	mem := memfs.New(memfs.WithBaseURL("https://cdn.example.com"))
	st := storage.New("memory", mem, storage.WithCDNDomain("https://cdn.example.com"))
	t.Cleanup(func() { require.NoError(t, st.Close()) })

	stack := newTestFileStack(t, st)
	uploadApp, events := stack.uploadApp, stack.events

	putCred, err := uploadApp.InitDirectUpload(ctx, command.InitDirectUploadCommand{
		Filename: "photo.bmp",
		FileSize: 12,
		Mode:     model.DirectUploadModePut,
	})
	require.NoError(t, err)
	require.Equal(t, http.MethodPut, putCred.Method)
	require.NotEmpty(t, putCred.URL)

	// Confirm before object exists keeps ticket pending.
	_, err = uploadApp.ConfirmDirectUpload(ctx, putCred.TicketID)
	require.ErrorIs(t, err, fileErrors.ErrFileNotFound)

	// Simulate client PUT directly to object storage.
	require.NoError(t, st.FS().Put(ctx, putCred.Path, strings.NewReader("0123456789ab")))

	confirmed, err := uploadApp.ConfirmDirectUpload(ctx, putCred.TicketID)
	require.NoError(t, err)
	require.Equal(t, putCred.Path, confirmed.Path)
	require.Equal(t, uint64(12), confirmed.Size)
	require.Equal(t, "https://cdn.example.com/"+putCred.Path, confirmed.URL)
	require.Len(t, events.events, 1)

	// Re-confirming an already confirmed ticket fails with not found.
	_, err = uploadApp.ConfirmDirectUpload(ctx, putCred.TicketID)
	require.ErrorIs(t, err, fileErrors.ErrDirectUploadNotFound)

	// POST policy direct upload.
	postCred, err := uploadApp.InitDirectUpload(ctx, command.InitDirectUploadCommand{
		Filename: "doc.pdf",
		FileSize: 8,
		Mode:     model.DirectUploadModePost,
	})
	require.NoError(t, err)
	require.Equal(t, http.MethodPost, postCred.Method)
	require.NotEmpty(t, postCred.Fields)
	require.NoError(t, st.FS().Put(ctx, postCred.Path, strings.NewReader("pdfbytes")))
	postConfirmed, err := uploadApp.ConfirmDirectUpload(ctx, postCred.TicketID)
	require.NoError(t, err)
	require.Equal(t, uint64(8), postConfirmed.Size)

	// Direct upload content sniffing blocks disguised HTML and cleans up the storage object.
	evilCred, err := uploadApp.InitDirectUpload(ctx, command.InitDirectUploadCommand{
		Filename: "fake.png",
		FileSize: 38,
		Mode:     model.DirectUploadModePut,
	})
	require.NoError(t, err)
	require.NoError(t, st.FS().Put(ctx, evilCred.Path, strings.NewReader("<html><script>alert(1)</script></html>")))
	_, err = uploadApp.ConfirmDirectUpload(ctx, evilCred.TicketID)
	require.ErrorIs(t, err, fileErrors.ErrFileInvalidType)
	exists, err := st.FS().Exists(ctx, evilCred.Path)
	require.NoError(t, err)
	require.False(t, exists)

	// Expired unconfirmed direct uploads are cleaned up along with their orphan storage objects.
	expCred, err := uploadApp.InitDirectUpload(ctx, command.InitDirectUploadCommand{
		Filename: "abandoned.txt",
		FileSize: 9,
		Mode:     model.DirectUploadModePut,
	})
	require.NoError(t, err)
	require.NoError(t, st.FS().Put(ctx, expCred.Path, strings.NewReader("abandoned")))
	stack.uploadRepo.mu.Lock()
	stack.uploadRepo.direct[expCred.TicketID].ExpiresAt = time.Now().Add(-time.Minute)
	stack.uploadRepo.mu.Unlock()

	require.NoError(t, uploadApp.CleanupExpiredDirectUploads(ctx))
	exists, err = st.FS().Exists(ctx, expCred.Path)
	require.NoError(t, err)
	require.False(t, exists)
	_, err = uploadApp.ConfirmDirectUpload(ctx, expCred.TicketID)
	require.ErrorIs(t, err, fileErrors.ErrDirectUploadNotFound)

	// 2. Local driver cleanly reports ErrDirectUploadUnsupported.
	localDrv, err := local.New(local.Config{RootPath: t.TempDir()})
	require.NoError(t, err)
	localSt := storage.New("local", localDrv)
	t.Cleanup(func() { require.NoError(t, localSt.Close()) })
	localUploadApp := newTestFileStack(t, localSt).uploadApp

	_, err = localUploadApp.InitDirectUpload(ctx, command.InitDirectUploadCommand{
		Filename: "doc.pdf",
		FileSize: 10,
		Mode:     model.DirectUploadModePut,
	})
	require.ErrorIs(t, err, fileErrors.ErrDirectUploadUnsupported)
}

package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"

	"github.com/goairix/fs"
	"github.com/goairix/fs/driver/local"
)

// localMultipartFS uses the same manifest for the SDK's file operations and checked cleanup.
type localMultipartFS struct {
	fs.FileSystem
	uploads localUploads
}

func (s *localMultipartFS) Uploader() fs.Uploader { return &s.uploads }

type localUploads struct {
	fs.Uploader
	files fs.FileSystem
	state local.MultipartStorage
}

// CompleteMultipartUpload publishes atomically after all tracked parts and their manifest
// have been retired. Abort can locate the staging file using the SQL record alone.
func (s *localUploads) CompleteMultipartUpload(
	ctx context.Context,
	path string,
	id string,
	parts []fs.MultipartPart,
	opts ...fs.Option,
) error {
	m, err := s.state.Get(id)
	if err != nil {
		return err
	}
	if m.Path != path {
		return fmt.Errorf("multipart path does not match upload %s", id)
	}
	if err := s.files.MakeDir(ctx, filepath.Dir(path), 0755); err != nil {
		return err
	}
	stage := mergePath(m.Path, m.UploadID)
	out, err := s.files.Create(ctx, stage, opts...)
	if err != nil {
		return err
	}
	outClosed := false
	defer func() {
		if !outClosed {
			_ = out.Close()
			_ = s.removeStage(context.WithoutCancel(ctx), stage)
		}
	}()
	err = copyLocalParts(ctx, out, m, parts)
	outClosed = true
	if err = errors.Join(err, out.Close()); err != nil {
		return errors.Join(err, s.files.Remove(ctx, stage))
	}
	if err := removeLocalParts(ctx, m); err != nil {
		return errors.Join(err, s.removeStage(ctx, stage))
	}
	if err := s.state.Delete(id); err != nil {
		return errors.Join(err, s.removeStage(ctx, stage))
	}
	if err := s.files.Rename(ctx, stage, path); err != nil {
		return errors.Join(err, s.removeStage(ctx, stage))
	}
	return nil
}

// mergePath is recoverable from the manifest after interruption during the copy.
func mergePath(path, id string) string { return path + ".multipart-" + id }

func copyLocalParts(ctx context.Context, out io.Writer, m *local.MultipartUpload, parts []fs.MultipartPart) error {
	for _, part := range parts {
		if err := ctx.Err(); err != nil {
			return err
		}
		name, ok := m.Parts[part.PartNumber]
		if !ok {
			return fmt.Errorf("part %d not found", part.PartNumber)
		}
		in, err := os.Open(name)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, in)
		if err = errors.Join(err, in.Close()); err != nil {
			return err
		}
	}
	return nil
}

// AbortMultipartUpload retains the manifest on an I/O error so the next cleanup can retry.
func (s *localUploads) AbortMultipartUpload(ctx context.Context, path string, id string, _ ...fs.Option) error {
	m, err := s.state.Get(id)
	// The pinned fs file backend returns an untyped error for a missing manifest.
	if errors.Is(err, os.ErrNotExist) || (err != nil && err.Error() == "upload ID not found") {
		return s.removeStage(ctx, mergePath(path, id))
	}
	if err != nil {
		return err
	}
	if err := removeLocalParts(ctx, m); err != nil {
		return err
	}
	if err := s.removeStage(ctx, mergePath(m.Path, m.UploadID)); err != nil {
		return err
	}
	return s.state.Delete(id)
}

func removeLocalParts(ctx context.Context, m *local.MultipartUpload) error {
	for _, part := range m.Parts {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := os.Remove(part); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (s *localUploads) removeStage(ctx context.Context, stage string) error {
	if err := s.files.Remove(ctx, stage); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// UploadPart atomically replaces a retried part at its original path. The SQL row lock
// serializes manifest updates, so cleanup can always find every acknowledged part.
func (s *localUploads) UploadPart(
	ctx context.Context,
	path string,
	id string,
	number int,
	r io.Reader,
	opts ...fs.Option,
) (string, error) {
	m, err := s.state.Get(id)
	if err != nil {
		return "", err
	}
	old, ok := m.Parts[number]
	if !ok {
		return s.Uploader.UploadPart(ctx, path, id, number, r, opts...)
	}
	f, err := os.CreateTemp(filepath.Dir(old), "part-replacement-*")
	if err != nil {
		return "", err
	}
	fileClosed := false
	defer func() {
		if !fileClosed {
			_ = f.Close()
		}
		_ = os.Remove(f.Name())
	}()
	_, err = io.Copy(f, &ctxReader{ctx: ctx, r: r})
	fileClosed = true
	if err = errors.Join(err, f.Close()); err != nil {
		return "", err
	}
	return old, os.Rename(f.Name(), old)
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// ListUploadedParts supports sparse and one-based part numbers when resuming an upload.
func (s *localUploads) ListUploadedParts(
	_ context.Context,
	_ string,
	id string,
	_ ...fs.Option,
) ([]fs.MultipartPart, error) {
	m, err := s.state.Get(id)
	if err != nil {
		return nil, err
	}
	parts := make([]fs.MultipartPart, 0, len(m.Parts))
	for number, name := range m.Parts {
		info, err := os.Stat(name)
		if err != nil {
			return nil, err
		}
		parts = append(parts, fs.MultipartPart{
			PartNumber: number,
			ETag:       name,
			Size:       info.Size(),
		})
	}
	sort.Slice(parts, func(i, j int) bool { return parts[i].PartNumber < parts[j].PartNumber })
	return parts, nil
}

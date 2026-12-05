package storage_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/fs"
	"github.com/stretchr/testify/require"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/storage"
)

// A failed unlink must leave the manifest available for the next sweep.
func TestLocalAbortRetriesBeforeRetiringManifest(t *testing.T) {
	cfg := &config.Config{}
	cfg.Storage.Driver, cfg.Storage.Local.RootPath = "local", t.TempDir()
	s, err := storage.Open(cfg, nil)
	require.NoError(t, err)
	u := s.FileSystem().Uploader()
	id, err := u.InitMultipartUpload(t.Context(), "document")
	require.NoError(t, err)
	name, err := u.UploadPart(
		t.Context(),
		"document",
		id,
		1,
		strings.NewReader("part"),
	)
	require.NoError(t, err)
	require.NoError(t, os.Remove(name))
	require.NoError(t, os.Mkdir(name, 0700))
	t.Cleanup(func() { _ = os.RemoveAll(name) })
	block := filepath.Join(name, "in-use")
	require.NoError(t, os.WriteFile(block, nil, 0600))
	require.Error(t, u.AbortMultipartUpload(t.Context(), "document", id))
	require.FileExists(t, filepath.Join(cfg.Storage.Local.RootPath, ".multipart", id+".json"))
	require.NoError(t, os.Remove(block))
	require.NoError(t, u.AbortMultipartUpload(t.Context(), "document", id))
	require.NoDirExists(t, name)
	require.NoFileExists(t, filepath.Join(cfg.Storage.Local.RootPath, ".multipart", id+".json"))
	require.NoError(t, u.AbortMultipartUpload(t.Context(), "document", id))
}

func TestLocalCompleteCleansUnlistedPartsAndPreservesDestinationOnFailure(t *testing.T) {
	for _, invalid := range []bool{false, true} {
		cfg := &config.Config{}
		root := t.TempDir()
		cfg.Storage.Driver, cfg.Storage.Local.RootPath = "local", root
		s, err := storage.Open(cfg, nil)
		require.NoError(t, err)
		u := s.FileSystem().Uploader()
		const path = "doc"
		require.NoError(t, os.WriteFile(filepath.Join(root, path), []byte("old"), 0600))
		id, err := u.InitMultipartUpload(t.Context(), path)
		require.NoError(t, err)
		t.Cleanup(func() { _ = u.AbortMultipartUpload(t.Context(), path, id) })
		saved, err := u.UploadPart(
			t.Context(),
			path,
			id,
			1,
			strings.NewReader("new"),
		)
		require.NoError(t, err)
		other, err := u.UploadPart(
			t.Context(),
			path,
			id,
			2,
			strings.NewReader("extra"),
		)
		require.NoError(t, err)
		parts := []fs.MultipartPart{{PartNumber: 1}}
		if invalid {
			parts = append(parts, fs.MultipartPart{PartNumber: 3})
		}
		err = u.CompleteMultipartUpload(t.Context(), path, id, parts)
		body, readErr := os.ReadFile(filepath.Join(root, path))
		require.NoError(t, readErr)
		if invalid {
			require.Error(t, err)
			require.Equal(t, "old", string(body))
			require.FileExists(t, saved)
			require.FileExists(t, other)
			require.NoError(t, u.AbortMultipartUpload(t.Context(), path, id))
		} else {
			require.NoError(t, err)
			require.Equal(t, "new", string(body))
		}
		require.NoFileExists(t, saved)
		require.NoFileExists(t, other)
		require.NoFileExists(t, filepath.Join(root, ".multipart", id+".json"))
	}
}

// A failed cleanup must leave any prior published file intact.
func TestLocalCompleteDoesNotPublishBeforeCleanup(t *testing.T) {
	cfg := &config.Config{}
	root := t.TempDir()
	cfg.Storage.Driver, cfg.Storage.Local.RootPath = "local", root
	s, err := storage.Open(cfg, nil)
	require.NoError(t, err)
	u := s.FileSystem().Uploader()
	const path = "doc"
	id, err := u.InitMultipartUpload(t.Context(), path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = u.AbortMultipartUpload(t.Context(), path, id) })
	_, err = u.UploadPart(
		t.Context(),
		path,
		id,
		1,
		strings.NewReader("publish"),
	)
	require.NoError(t, err)
	other, err := u.UploadPart(
		t.Context(),
		path,
		id,
		2,
		strings.NewReader("other"),
	)
	require.NoError(t, err)
	require.NoError(t, os.Remove(other))
	require.NoError(t, os.Mkdir(other, 0700))
	t.Cleanup(func() { _ = os.RemoveAll(other) })
	require.NoError(t, os.WriteFile(filepath.Join(other, "busy"), nil, 0600))
	require.Error(t, u.CompleteMultipartUpload(
		t.Context(),
		path,
		id,
		[]fs.MultipartPart{{PartNumber: 1}},
	))
	require.NoFileExists(t, filepath.Join(root, path))
	require.FileExists(t, filepath.Join(root, ".multipart", id+".json"))
}

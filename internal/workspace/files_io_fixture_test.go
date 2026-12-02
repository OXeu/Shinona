package workspace

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

type ioArchiveFixture struct {
	name string
	data []byte
	kind byte
}

func makeIOArchive(t *testing.T, extension string, entries ...ioArchiveFixture) []byte {
	t.Helper()
	var data bytes.Buffer
	if extension == ".zip" {
		writer := zip.NewWriter(&data)
		for _, entry := range entries {
			header := &zip.FileHeader{Name: entry.name, Method: zip.Deflate}
			if entry.kind == tar.TypeSymlink {
				header.SetMode(os.ModeSymlink | 0o777)
			}
			file, err := writer.CreateHeader(header)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := file.Write(entry.data); err != nil {
				t.Fatal(err)
			}
		}
		closeIOFixture(t, writer)
		return data.Bytes()
	}
	gz := gzip.NewWriter(&data)
	writer := tar.NewWriter(gz)
	for _, entry := range entries {
		header := &tar.Header{Name: entry.name, Size: int64(len(entry.data)), Mode: 0o644, Typeflag: entry.kind}
		if entry.kind == tar.TypeSymlink || entry.kind == tar.TypeLink {
			header.Linkname = "first"
		}
		if err := writer.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write(entry.data); err != nil {
			t.Fatal(err)
		}
	}
	closeIOFixture(t, writer)
	closeIOFixture(t, gz)
	return data.Bytes()
}

func unpackIOArchive(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	stream, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer closeIOFixture(t, stream)
	reader := tar.NewReader(stream)
	files := make(map[string][]byte)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return files
		}
		if err != nil {
			t.Fatal(err)
		}
		if header.Typeflag != tar.TypeDir {
			files[header.Name], err = io.ReadAll(reader)
			if err != nil {
				t.Fatal(err)
			}
		} else if filepath.Base(header.Name) == ".git" {
			t.Fatalf("archive contains Git metadata directory %q", header.Name)
		}
	}
}

func rejectIOArchive(t *testing.T, extension string, data []byte, want error) {
	t.Helper()
	ws := &countingWorkspace{Workspace: localWorkspace{t.TempDir()}}
	_, err := New(ws).UploadFile(t.Context(), ".", "bad"+extension, data, true)
	if !errors.Is(err, ErrArchive) || !errors.Is(err, want) || ws.calls != 0 {
		t.Fatalf("invalid archive returned %v with %d sandbox commands", err, ws.calls)
	}
}

func closeIOFixture(t *testing.T, closer io.Closer) {
	t.Helper()
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
}

func linkIOFixture(t *testing.T, dir, name, target string) {
	t.Helper()
	if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
}

func readIOFixture(t *testing.T, dir, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

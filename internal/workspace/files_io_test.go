package workspace

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/OXeu/shinona/internal/sandbox"
)

type boundedIOWorkspace struct{ localWorkspace }

func (w boundedIOWorkspace) ReadFile(ctx context.Context, name string) ([]byte, error) {
	data, err := w.localWorkspace.ReadFile(ctx, name)
	if err != nil {
		return nil, err
	}
	return data, sandbox.CheckFileSize(len(data))
}

func (w boundedIOWorkspace) WriteFile(ctx context.Context, name string, data []byte) error {
	if err := sandbox.CheckFileSize(len(data)); err != nil {
		return err
	}
	return w.localWorkspace.WriteFile(ctx, name, data)
}

func fileIOFixture(t *testing.T) (string, Repository) {
	t.Helper()
	dir := t.TempDir()
	return dir, New(boundedIOWorkspace{localWorkspace{dir}})
}

func TestWriteTextFile(t *testing.T) {
	dir, repo := fileIOFixture(t)
	outside := t.TempDir()
	write(t, outside, "guard", "original")
	write(t, dir, ".git/config", "private")
	write(t, dir, "docs/script", "old")
	if err := os.Chmod(filepath.Join(dir, "docs/script"), 0o755); err != nil {
		t.Fatal(err)
	}
	linkIOFixture(t, dir, "outside", outside)
	linkIOFixture(t, dir, "final", filepath.Join(outside, "guard"))
	linkIOFixture(t, dir, "git-config", ".git/config")
	linkIOFixture(t, dir, "script", "docs/script")
	content := strings.Repeat("é", MaxEditableTextBytes/2)
	if err := repo.WriteTextFile(t.Context(), "script", content); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "docs/script"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 || string(readIOFixture(t, dir, "docs/script")) != content {
		t.Fatal("writing through an internal symlink did not preserve the file mode and content")
	}
	if err := repo.WriteTextFile(t.Context(), "docs/empty.txt", ""); err != nil || len(readIOFixture(t, dir, "docs/empty.txt")) != 0 {
		t.Fatalf("write empty file: %v", err)
	}
	for _, tt := range []struct {
		name, content string
		want          error
	}{
		{"big.txt", content + "x", ErrTooLarge},
		{"binary.txt", "\xff", ErrBinary},
		{".git/config", "new", ErrPath},
		{"git-config", "new", ErrPath},
		{"missing/file", "new", ErrPath},
		{"outside/file", "new", ErrPath},
		{"final", "new", ErrPath},
	} {
		if err := repo.WriteTextFile(t.Context(), tt.name, tt.content); !errors.Is(err, tt.want) {
			t.Errorf("WriteTextFile(%q) = %v, want %v", tt.name, err, tt.want)
		}
	}
	if got := string(readIOFixture(t, outside, "guard")); got != "original" {
		t.Fatalf("external file changed to %q", got)
	}
}

func TestUploadAndReadRawFile(t *testing.T) {
	dir, repo := fileIOFixture(t)
	if err := repo.CreateDirectory(t.Context(), "docs"); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, mediaType string
		data            []byte
	}{
		{"image.PNG", "image/png", bytes.Repeat([]byte("\x89PNG\r\n\x1a\n\x00\xff"), 20000)},
		{"file.pdf", "application/pdf", []byte("%PDF-1.7\n\xff\x00")},
		{"report.csv", "text/csv", []byte("a,b\n1,2\n")},
		{"README.md", "text/markdown", []byte("# Heading")},
		{"opaque", "application/pdf", []byte("%PDF-1.7")},
	} {
		name := "docs/" + tt.name
		paths, err := repo.UploadFile(t.Context(), "docs", tt.name, tt.data, false)
		if err != nil || !slices.Equal(paths, []string{name}) {
			t.Fatalf("UploadFile(%q) = %v, %v", name, paths, err)
		}
		file, err := repo.ReadRawFile(t.Context(), name, int64(len(tt.data)))
		if err != nil || file.Name != tt.name || file.Path != name || file.MediaType != tt.mediaType ||
			file.Size != int64(len(tt.data)) || !bytes.Equal(file.Data, tt.data) {
			t.Fatalf("ReadRawFile(%q) returned %s with %d bytes: %v", name, file.MediaType, file.Size, err)
		}
		if _, err := repo.ReadRawFile(t.Context(), name, file.Size-1); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("ReadRawFile(%q) with size limit returned %v", name, err)
		}
	}
	write(t, dir, "big", "")
	if err := os.Truncate(filepath.Join(dir, "big"), MaxRawDownloadBytes+1); err != nil {
		t.Fatal(err)
	}
	for _, cap := range []int64{0, MaxRawDownloadBytes + 100} {
		if _, err := repo.ReadRawFile(t.Context(), "big", cap); !errors.Is(err, ErrTooLarge) {
			t.Errorf("ReadRawFile cap %d returned %v", cap, err)
		}
	}
	if _, err := repo.UploadFile(t.Context(), ".", "large", make([]byte, MaxUploadBytes+1), false); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversized upload returned %v", err)
	}
	for _, bad := range []string{"../file", "/file", "dir/file", "dir\\file", ".git", ".", ".."} {
		if _, err := repo.UploadFile(t.Context(), ".", bad, nil, false); !errors.Is(err, ErrPath) {
			t.Errorf("UploadFile filename %q = %v", bad, err)
		}
	}
}

func TestUploadArchive(t *testing.T) {
	for _, extension := range []string{".zip", ".tar.gz", ".tgz"} {
		t.Run(extension, func(t *testing.T) {
			dir, repo := fileIOFixture(t)
			if err := repo.CreateDirectory(t.Context(), "import"); err != nil {
				t.Fatal(err)
			}
			entries := []ioArchiveFixture{
				{name: "nested/some file", data: []byte("\xff\x00")},
				{name: "note.txt", data: []byte("hello\n")},
				{name: "empty/", kind: tar.TypeDir},
			}
			data := makeIOArchive(t, extension, entries...)
			paths, err := repo.UploadFile(t.Context(), "import", "test"+extension, data, true)
			if err != nil || !slices.Equal(paths, []string{"import/nested/some file", "import/note.txt"}) {
				t.Fatalf("UploadFile: %v, %v", paths, err)
			}
			for _, entry := range entries[:2] {
				if got := readIOFixture(t, dir, "import/"+entry.name); !bytes.Equal(got, entry.data) {
					t.Errorf("extracted %q = %q", entry.name, got)
				}
			}
			info, err := os.Stat(filepath.Join(dir, "import/empty"))
			if err != nil || !info.IsDir() {
				t.Fatalf("empty directory missing: %v", err)
			}
		})
	}
}

func TestUploadRejectsArchiveBeforeAccessingWorkspace(t *testing.T) {
	for _, tt := range []struct {
		name, extension string
		entry           ioArchiveFixture
	}{
		{"zip slip", ".zip", ioArchiveFixture{name: "../escaped"}},
		{"tar slip", ".tgz", ioArchiveFixture{name: "later/../escaped"}},
		{"absolute path", ".tgz", ioArchiveFixture{name: "/tmp/escaped"}},
		{"windows absolute path", ".zip", ioArchiveFixture{name: "C:\\escaped"}},
		{"git metadata", ".zip", ioArchiveFixture{name: "repo/.git/config"}},
		{"git directory", ".tgz", ioArchiveFixture{name: "./.git/", kind: tar.TypeDir}},
		{"zip symlink", ".zip", ioArchiveFixture{name: "link", kind: tar.TypeSymlink}},
		{"tar symlink", ".tgz", ioArchiveFixture{name: "link", kind: tar.TypeSymlink}},
		{"tar hardlink", ".tgz", ioArchiveFixture{name: "link", kind: tar.TypeLink}},
		{"duplicate file", ".zip", ioArchiveFixture{name: "first"}},
		{"file used as a directory", ".zip", ioArchiveFixture{name: "first/child"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			data := makeIOArchive(t, tt.extension, ioArchiveFixture{name: "first"}, tt.entry)
			rejectIOArchive(t, tt.extension, data, ErrArchive)
		})
	}
}

func TestUploadRejectsArchiveLimitsAndCorruption(t *testing.T) {
	t.Run("entry count", func(t *testing.T) {
		entries := make([]ioArchiveFixture, maxArchiveEntries+1)
		for i := range entries {
			entries[i].name = fmt.Sprintf("file-%03d", i)
		}
		rejectIOArchive(t, ".zip", makeIOArchive(t, ".zip", entries...), ErrTooLarge)
	})
	t.Run("expanded size", func(t *testing.T) {
		first := ioArchiveFixture{name: "first", data: []byte("1")}
		second := ioArchiveFixture{name: "second", data: make([]byte, maxExpandedBytes)}
		for _, extension := range []string{".zip", ".tgz"} {
			rejectIOArchive(t, extension, makeIOArchive(t, extension, first, second), ErrTooLarge)
		}
	})
	t.Run("gzip checksum", func(t *testing.T) {
		data := makeIOArchive(t, ".tgz", ioArchiveFixture{name: "first"})
		data[len(data)-8] ^= 1
		rejectIOArchive(t, ".tgz", data, ErrArchive)
	})
}

func TestDownloadArchive(t *testing.T) {
	dir, repo := fileIOFixture(t)
	random := rand.NewChaCha8([32]byte{1})
	data := make([]byte, 3*sandbox.MaxFileBytes)
	_, _ = random.Read(data)
	write(t, dir, "docs/photo.png", string(data))
	write(t, dir, "docs/nested/.git/config", "secret")
	write(t, dir, "docs/worktree/.git", "gitdir: secret")
	write(t, dir, ".git/config", "secret")
	for _, tt := range []struct{ path, name, member string }{
		{".", "workspace.tar.gz", "./docs/photo.png"},
		{"docs", "docs.tar.gz", "./docs/photo.png"},
		{"docs/photo.png", "photo.png.tar.gz", "./photo.png"},
	} {
		file, err := repo.DownloadArchive(t.Context(), tt.path, 0)
		if err != nil || file.Name != tt.name || file.Path != tt.path ||
			file.MediaType != "application/gzip" || file.Size != int64(len(file.Data)) {
			t.Fatalf("DownloadArchive(%q) = %s, %d bytes, %v", tt.path, file.Name, file.Size, err)
		}
		files := unpackIOArchive(t, file.Data)
		if len(files) != 1 || !bytes.Equal(files[tt.member], data) {
			t.Errorf("unexpected archived files for %q: %v", tt.path, slices.Sorted(maps.Keys(files)))
		}
		if tt.path == "." {
			_, imported := fileIOFixture(t)
			paths, err := imported.UploadFile(t.Context(), ".", file.Name, file.Data, true)
			if err != nil || !slices.Equal(paths, []string{"docs/photo.png"}) {
				t.Fatalf("reimporting workspace archive returned %v, %v", paths, err)
			}
		}
	}
	if _, err := repo.DownloadArchive(t.Context(), "docs", 100); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversized archive returned %v", err)
	}
}

func TestWorkspaceIORejectsUnsafePaths(t *testing.T) {
	dir, repo := fileIOFixture(t)
	outside := t.TempDir()
	write(t, outside, "file", "outside")
	write(t, dir, "sub/.git/config", "private")
	linkIOFixture(t, dir, "outside", outside)
	linkIOFixture(t, dir, "git-dir", "sub/.git")
	linkIOFixture(t, dir, "file", filepath.Join(outside, "file"))
	for _, folder := range []string{"..", "outside", "git-dir"} {
		if _, err := repo.UploadFile(t.Context(), folder, "upload", nil, false); !errors.Is(err, ErrPath) {
			t.Errorf("UploadFile in %q = %v", folder, err)
		}
	}
	for _, bad := range []string{"../file", "/file", "sub/.git/config", "outside/file", "git-dir/config"} {
		if _, err := repo.DownloadArchive(t.Context(), bad, 0); !errors.Is(err, ErrPath) {
			t.Errorf("DownloadArchive(%q) = %v", bad, err)
		}
		if _, err := repo.ReadRawFile(t.Context(), bad, 0); !errors.Is(err, ErrPath) {
			t.Errorf("ReadRawFile(%q) = %v", bad, err)
		}
		if err := repo.CreateDirectory(t.Context(), bad); !errors.Is(err, ErrPath) {
			t.Errorf("CreateDirectory(%q) = %v", bad, err)
		}
		if err := repo.DeletePath(t.Context(), bad); !errors.Is(err, ErrPath) {
			t.Errorf("DeletePath(%q) = %v", bad, err)
		}
	}
	if _, err := repo.ReadRawFile(t.Context(), "file", 0); !errors.Is(err, ErrPath) {
		t.Fatalf("raw read of external symlink = %v", err)
	}
	if _, err := repo.DownloadArchive(t.Context(), "outside", 0); !errors.Is(err, ErrPath) {
		t.Fatalf("archive of external symlink = %v", err)
	}
	for _, bad := range []string{".", "sub", "sub/.git"} {
		if err := repo.DeletePath(t.Context(), bad); !errors.Is(err, ErrPath) {
			t.Errorf("DeletePath(%q) = %v", bad, err)
		}
	}
}

func TestCreateDirectoryAndDeletePath(t *testing.T) {
	dir, repo := fileIOFixture(t)
	outside := t.TempDir()
	write(t, outside, "file", "outside")
	linkIOFixture(t, dir, "external-link", outside)
	for range 2 {
		if err := repo.CreateDirectory(t.Context(), "-dir/nested"); err != nil {
			t.Fatal(err)
		}
	}
	write(t, dir, "-dir/nested/file", "test")
	for _, name := range []string{"-dir/nested/file", "-dir", "external-link"} {
		if err := repo.DeletePath(t.Context(), name); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%q remains after deletion: %v", name, err)
		}
	}
	if got := string(readIOFixture(t, outside, "file")); got != "outside" {
		t.Fatalf("external file changed to %q", got)
	}
}

package workspace

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
)

const (
	maxArchiveEntries = 500
	maxExpandedBytes  = MaxUploadBytes * 2
	// Bound tar headers, alignment padding, and extended metadata as well as payloads.
	maxTarStreamBytes = maxExpandedBytes + (4 << 20)
)

type archiveEntry struct {
	name      string
	data      []byte
	directory bool
}

type archiveEntries struct {
	entries []archiveEntry
	kinds   map[string]bool
	size    uint64
}

func (r Repository) extractArchive(ctx context.Context, folder, filename string, data []byte) ([]string, error) {
	archive := archiveEntries{kinds: make(map[string]bool)}
	lowerName := strings.ToLower(filename)
	var err error
	switch {
	case strings.HasSuffix(lowerName, ".zip"):
		err = archive.readZIP(data)
	case strings.HasSuffix(lowerName, ".tar.gz"), strings.HasSuffix(lowerName, ".tgz"):
		err = archive.readTarGzip(data)
	default:
		err = errors.New("unsupported archive extension")
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrArchive, err)
	}
	if err := archive.validateTree(folder); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrArchive, err)
	}
	if _, err := r.runFileIO(ctx, resolveDirectory, folder); err != nil {
		return nil, err
	}
	return r.writeArchiveEntries(ctx, folder, archive.entries)
}

func (r Repository) writeArchiveEntries(ctx context.Context, folder string, entries []archiveEntry) ([]string, error) {
	written := make([]string, 0, len(entries))
	directories := map[string]bool{folder: true}
	for _, entry := range entries {
		if entry.name == "." {
			continue
		}
		name := path.Join(folder, entry.name)
		dir := path.Dir(name)
		if entry.directory {
			dir = name
		}
		if !directories[dir] {
			if err := r.CreateDirectory(ctx, dir); err != nil {
				return nil, err
			}
			directories[dir] = true
		}
		if !entry.directory {
			if err := r.writeFile(ctx, name, entry.data); err != nil {
				return nil, err
			}
			written = append(written, name)
		}
	}
	return written, nil
}

func (a *archiveEntries) readZIP(data []byte) error {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	if len(reader.File) > maxArchiveEntries {
		return ErrTooLarge
	}
	for _, file := range reader.File {
		mode := file.Mode()
		if !mode.IsRegular() && mode.Type() != fs.ModeDir {
			return fmt.Errorf("unsupported ZIP entry %q", file.Name)
		}
		entry, err := a.add(file.Name, mode.IsDir(), file.UncompressedSize64)
		if err != nil {
			return err
		}
		if entry.directory {
			continue
		}
		if err := entry.readZIPFile(file); err != nil {
			return err
		}
	}
	return nil
}

func (e *archiveEntry) readZIPFile(file *zip.File) error {
	reader, err := file.Open()
	if err != nil {
		return err
	}
	defer reader.Close()
	return e.read(reader, int64(file.UncompressedSize64))
}

func (a *archiveEntries) readTarGzip(data []byte) error {
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer func() { _ = reader.Close() }()
	limit := &io.LimitedReader{R: reader, N: maxTarStreamBytes + 1}
	if err := a.readTar(tar.NewReader(limit)); err != nil {
		return err
	}
	// Finish the gzip stream to verify its checksum and reject hidden entries after the end marker.
	if _, err := io.Copy(tarPadding{}, limit); err != nil {
		return err
	}
	if limit.N == 0 {
		return ErrTooLarge
	}
	return nil
}

func (a *archiveEntries) readTar(reader *tar.Reader) error {
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if header.Typeflag != tar.TypeReg && header.Typeflag != tar.TypeDir {
			return fmt.Errorf("unsupported tar entry %q", header.Name)
		}
		entry, err := a.add(header.Name, header.Typeflag == tar.TypeDir, uint64(header.Size))
		if err != nil {
			return err
		}
		if !entry.directory {
			if err := entry.read(reader, header.Size); err != nil {
				return err
			}
		}
	}
}

func (a *archiveEntries) add(name string, directory bool, size uint64) (*archiveEntry, error) {
	if len(a.entries) == maxArchiveEntries || size > maxExpandedBytes-a.size {
		return nil, ErrTooLarge
	}
	if directory && name == "./" {
		name = "."
	}
	name = strings.TrimPrefix(name, "./")
	if directory {
		if size != 0 {
			return nil, errors.New("archive directory has file data")
		}
		name = strings.TrimSuffix(name, "/")
	}
	if (!directory || name != ".") && (!validPath(name) || strings.ContainsRune(name, '\\') || archiveDrivePath(name)) {
		return nil, fmt.Errorf("unsafe archive entry %q", name)
	}
	if _, exists := a.kinds[name]; exists {
		return nil, fmt.Errorf("duplicate archive entry %q", name)
	}
	a.kinds[name] = directory
	a.size += size
	a.entries = append(a.entries, archiveEntry{name: name, directory: directory})
	return &a.entries[len(a.entries)-1], nil
}

func archiveDrivePath(name string) bool {
	if len(name) < 2 || name[1] != ':' {
		return false
	}
	first := name[0] | 0x20
	return first >= 'a' && first <= 'z'
}

func (a *archiveEntries) validateTree(folder string) error {
	for _, entry := range a.entries {
		if entry.name == "." {
			continue
		}
		if !validPath(path.Join(folder, entry.name)) {
			return fmt.Errorf("unsafe destination for archive entry %q", entry.name)
		}
		for parent := path.Dir(entry.name); parent != "."; parent = path.Dir(parent) {
			if directory, exists := a.kinds[parent]; exists && !directory {
				return fmt.Errorf("archive entry %q has a file as its parent", entry.name)
			}
		}
	}
	return nil
}

func (e *archiveEntry) read(reader io.Reader, size int64) error {
	data, err := io.ReadAll(io.LimitReader(reader, size+1))
	if err != nil {
		return err
	}
	if int64(len(data)) != size {
		return errors.New("archive entry size does not match its header")
	}
	e.data = data
	return nil
}

type tarPadding struct{}

func (tarPadding) Write(data []byte) (int, error) {
	if len(bytes.Trim(data, "\x00")) != 0 {
		return 0, errors.New("unexpected data after end of tar archive")
	}
	return len(data), nil
}

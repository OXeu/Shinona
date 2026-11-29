package sshsandbox

import (
	"archive/tar"
	"errors"
	"io"
	"slices"
	"testing"
)

func TestDefaultContainerConfigRunsAsRoot(t *testing.T) {
	config := DefaultContainerConfig()
	if config.UID != 0 || config.GID != 0 {
		t.Fatalf("default container user = %d:%d, want 0:0", config.UID, config.GID)
	}
	if err := config.Validate(); err != nil {
		t.Fatalf("default container config: %v", err)
	}
	args := config.createArgs("fixture", "image")
	index := slices.Index(args, "--user")
	if index < 0 || args[index+1] != "0:0" {
		t.Fatalf("container user argument = %v, want 0:0", args)
	}
}

func TestDefaultContainerDirectoriesBelongToRoot(t *testing.T) {
	config := DefaultContainerConfig()
	archive, err := config.directories()
	if err != nil {
		t.Fatal(err)
	}
	reader := tar.NewReader(archive)
	count := 0
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		count++
		if header.Uid != 0 || header.Gid != 0 {
			t.Errorf("directory %q owner = %d:%d, want 0:0", header.Name, header.Uid, header.Gid)
		}
	}
	if count != 2 {
		t.Fatalf("directory count = %d, want 2", count)
	}
}

func TestContainerConfigRejectsNegativeUserIDs(t *testing.T) {
	config := DefaultContainerConfig()
	config.UID = -1
	if err := config.Validate(); err == nil {
		t.Fatal("negative UID must be rejected")
	}
	config = DefaultContainerConfig()
	config.GID = -1
	if err := config.Validate(); err == nil {
		t.Fatal("negative GID must be rejected")
	}
}

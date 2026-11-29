//go:build !nosqlite

package main

import "testing"

func TestSSHContainerConfigAcceptsRootIDs(t *testing.T) {
	t.Setenv("SHINONA_SSH_CONTAINER_UID", "0")
	t.Setenv("SHINONA_SSH_CONTAINER_GID", "0")
	config, err := sshContainerConfig(environment{})
	if err != nil {
		t.Fatalf("root container IDs must be valid: %v", err)
	}
	if config.UID != 0 || config.GID != 0 {
		t.Fatalf("container user = %d:%d, want 0:0", config.UID, config.GID)
	}
}

func TestSSHContainerConfigRejectsNegativeIDs(t *testing.T) {
	t.Setenv("SHINONA_SSH_CONTAINER_UID", "-1")
	if _, err := sshContainerConfig(environment{}); err == nil {
		t.Fatal("negative container UID must be rejected")
	}
	t.Setenv("SHINONA_SSH_CONTAINER_UID", "0")
	t.Setenv("SHINONA_SSH_CONTAINER_GID", "-1")
	if _, err := sshContainerConfig(environment{}); err == nil {
		t.Fatal("negative container GID must be rejected")
	}
}

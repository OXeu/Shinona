package sshsandbox

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
)

func TestProvisionGateScopesProjectToConnectionPoolAndHost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pool := &ProjectConnections{}
		identity := connectionIdentity{address: "first.test:22", hostFingerprint: "first-host", user: "first", keyFingerprint: "first-key"}
		first := &Provider{projects: pool, identity: identity}
		rotated := *first
		rotated.identity.user = "second"
		rotated.identity.keyFingerprint = "second-key"
		otherAddress := *first
		otherAddress.identity.address = "second.test:22"
		otherHostKey := *first
		otherHostKey.identity.hostFingerprint = "second-host"
		separate := &Provider{projects: &ProjectConnections{}, identity: identity}
		spec := sandbox.Spec{OwnerID: "owner", ProjectID: "project"}
		release, err := first.lockProject(t.Context(), spec)
		if err != nil {
			t.Fatal(err)
		}
		defer release()

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if unlock, err := rotated.lockProject(ctx, spec); !errors.Is(err, context.DeadlineExceeded) {
			if unlock != nil {
				unlock()
			}
			t.Fatalf("rotated credentials must wait for the existing gate: %v", err)
		}
		for _, provider := range []*Provider{&otherAddress, &otherHostKey, separate} {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			unlock, err := provider.lockProject(ctx, spec)
			cancel()
			if err != nil {
				t.Fatalf("independent provisioning gate for %+v: %v", provider.identity, err)
			}
			unlock()
		}
	})
}

func TestLegacyLimitTrackerRecordsLatestLimitsAndBoundsEntries(t *testing.T) {
	var tracker legacyLimitTracker
	key := legacyContainerKey{id: "legacy"}
	initial := resourceLimits{cpus: 1}
	updated := resourceLimits{cpus: 2}
	tracker.remember(key, initial)
	tracker.remember(key, updated)
	if tracker.matches(key, initial) || !tracker.matches(key, updated) {
		t.Fatal("tracker did not retain the most recently applied limits")
	}
	otherHost := legacyContainerKey{connection: connectionIdentity{address: "other.test:22"}, id: key.id}
	if tracker.matches(otherHost, updated) {
		t.Fatal("tracker reused an entry from another SSH host")
	}
	for i := range maxTrackedLegacyContainers {
		tracker.remember(legacyContainerKey{id: strconv.Itoa(i)}, updated)
	}
	if got := len(tracker.applied); got != maxTrackedLegacyContainers {
		t.Fatalf("tracked %d containers, want %d", got, maxTrackedLegacyContainers)
	}
}

package sshsandbox

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
)

func TestProvisionGateScopesProjectToConnectionPoolAndHost(t *testing.T) {
	pool := &ProjectConnections{}
	first := &Provider{projects: pool, identity: connectionIdentity{address: "first.test:22"}}
	reloaded := &Provider{projects: pool, identity: first.identity}
	second := &Provider{projects: pool, identity: connectionIdentity{address: "second.test:22"}}
	separate := &Provider{projects: &ProjectConnections{}, identity: first.identity}
	spec := sandbox.Spec{OwnerID: "owner", ProjectID: "project"}
	release, err := first.lockProject(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	key := provisionKey{connection: reloaded.connectionKey(spec), project: spec.ProjectKey()}
	if unlock, ok := reloaded.projects.gates.TryAcquire(key, false); ok {
		unlock()
		t.Fatal("reloaded provider could provision a project with an outstanding gate")
	}
	for _, provider := range []*Provider{second, separate} {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		unlock, err := provider.lockProject(ctx, spec)
		cancel()
		if err != nil {
			t.Fatalf("independent provisioning gate: %v", err)
		}
		unlock()
	}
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

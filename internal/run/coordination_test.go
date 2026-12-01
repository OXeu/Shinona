package run

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
)

type controlCalls struct {
	RunControlRepository
	stop    func(context.Context, string, string, string, time.Time) error
	account func(context.Context, string, time.Time) error
}

func (c controlCalls) RequestStop(ctx context.Context, owner, session, id string, now time.Time) error {
	return c.stop(ctx, owner, session, id, now)
}

func (c controlCalls) StopAccountRuns(ctx context.Context, owner string, now time.Time) error {
	return c.account(ctx, owner, now)
}

func TestStopWritesRequestBeforeCancelingLocalTurn(t *testing.T) {
	ctx := t.Context()
	controls := &Controls{}
	turnCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	active := controls.register(*claimedStep("turn"), turnCtx, cancel)
	var called bool
	control := controlCalls{stop: func(got context.Context, owner, session, id string, at time.Time) error {
		called = true
		if got != ctx || owner != active.item.OwnerID || session != active.item.SessionID || id != active.item.ID || at.IsZero() {
			t.Fatal("stop did not forward the request context and scope")
		}
		if active.ctx.Err() != nil {
			t.Fatal("local execution canceled before the database recorded the stop")
		}
		return nil
	}}
	service := NewService(ServiceStores{RunControl: control}, nil, nil, controls, nil, DefaultWorkspaceTimeouts())
	if err := service.Stop(ctx, active.item.OwnerID, active.item.SessionID, active.item.ID); err != nil {
		t.Fatal(err)
	}
	if !called || !errors.Is(active.ctx.Err(), context.Canceled) {
		t.Fatal("stop did not record the request and cancel local execution")
	}
}

func TestAccountDeletedUsesBoundedContextForStoredRuns(t *testing.T) {
	var called bool
	control := controlCalls{account: func(ctx context.Context, owner string, now time.Time) error {
		called = true
		deadline, bounded := ctx.Deadline()
		if owner != "owner" || now.IsZero() || !bounded || deadline.Before(now) {
			t.Fatal("account cleanup did not forward the account with a bounded context")
		}
		return nil
	}}
	service := NewService(ServiceStores{RunControl: control}, nil, nil, &Controls{}, nil, DefaultWorkspaceTimeouts())
	service.AccountDeleted("owner")
	if !called {
		t.Fatal("account cleanup did not reach the run store")
	}
}

type projectLockCalls struct {
	acquire func(context.Context, string, string, string, time.Time, time.Duration) (bool, error)
	release func(context.Context, string, string, string) error
}

func (p projectLockCalls) AcquireProjectLock(
	ctx context.Context, owner, project, holder string, now time.Time, ttl time.Duration,
) (bool, error) {
	return p.acquire(ctx, owner, project, holder, now, ttl)
}

func (p projectLockCalls) ReleaseProjectLock(ctx context.Context, owner, project, holder string) error {
	return p.release(ctx, owner, project, holder)
}

func TestSandboxChangeReleasesDatabaseLockAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	limits := DefaultWorkspaceTimeouts()
	var order []string
	locked := false
	locks := projectLockCalls{
		acquire: func(ctx context.Context, owner, project, holder string, now time.Time, ttl time.Duration) (bool, error) {
			if ctx.Err() != nil || owner != "owner" || project != "" || holder != "operation" || now.IsZero() || ttl != limits.Lifecycle {
				t.Fatal("invalid project lock request")
			}
			order = append(order, "acquire")
			return locked, nil
		},
		release: func(ctx context.Context, owner, project, holder string) error {
			if ctx.Err() != nil || owner != "owner" || project != "" || holder != "operation" {
				t.Fatal("project lock release inherited cancellation or used a different scope")
			}
			if _, bounded := ctx.Deadline(); !bounded {
				t.Fatal("project lock release is unbounded")
			}
			order = append(order, "release")
			return nil
		},
	}
	service := NewService(ServiceStores{Projects: &projectCleanupRepository{}, ProjectLocks: locks}, nil,
		func() string { return "operation" }, &Controls{}, nil, limits)
	change := func(ctx context.Context, _ ProjectSandboxConfig, _ sandbox.Spec) error {
		order = append(order, "change")
		cancel()
		return ctx.Err()
	}
	if err := service.changeProjectSandbox(ctx, "owner", "", change); !errors.Is(err, ErrWorkspaceBusy) {
		t.Fatalf("locked project allowed a sandbox change: %v", err)
	}
	locked = true
	if err := service.changeProjectSandbox(ctx, "owner", "", change); !errors.Is(err, context.Canceled) {
		t.Fatalf("sandbox change did not return cancellation: %v", err)
	}
	if !slices.Equal(order, []string{"acquire", "acquire", "change", "release"}) {
		t.Fatalf("project lock lifetime: %v", order)
	}
}

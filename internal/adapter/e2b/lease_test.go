package e2b

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	sdk "github.com/eric642/e2b-go-sdk"

	"github.com/OXeu/shinona/internal/sandbox"
)

func TestProjectLeasesWarmHandleExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var leases ProjectLeases
		key := leaseKey{}
		box := &sdk.Sandbox{ID: "box"}
		leases.rememberWarm(key, box, 0)
		if leases.warmBox(key, box.ID, 0) != nil {
			t.Fatal("cached a sandbox with no timeout")
		}
		timeout := 6 * time.Minute
		leases.rememberWarm(key, box, timeout)
		leases.evictWarm(key, "another-box")
		if leases.warmBox(key, "another-box", timeout) != nil || leases.warmBox(key, box.ID, timeout/2) != nil {
			t.Fatal("reused a sandbox with a different ID or timeout")
		}
		time.Sleep(2*time.Minute - time.Nanosecond)
		if leases.warmBox(key, box.ID, timeout) != box {
			t.Fatal("sandbox is missing before the cache window ends")
		}
		time.Sleep(time.Nanosecond)
		if leases.warmBox(key, box.ID, timeout) != nil || len(leases.warm) != 0 {
			t.Fatal("sandbox remained cached at expiry")
		}

		timeout = 2 * time.Minute
		leases.rememberWarm(key, box, timeout)
		time.Sleep(time.Minute)
		if leases.warmBox(key, box.ID, timeout) != nil {
			t.Fatal("a sandbox with a short timeout stayed cached past half its timeout")
		}
	})
}

func TestReconnectingWithNewTimeoutUpdatesActiveRenewals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := openStore(t)
		seedWorkspaceOwner(t, store, "owner", "project")
		var windowsMu sync.Mutex
		var windows []int
		client := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
			response := &http.Response{StatusCode: http.StatusNoContent, Header: make(http.Header), Body: http.NoBody}
			switch r.URL.Path {
			case "/sandboxes", "/sandboxes/box/connect":
				response.StatusCode = http.StatusOK
				if r.URL.Path == "/sandboxes" {
					response.StatusCode = http.StatusCreated
				}
				response.Header.Set("Content-Type", "application/json")
				response.Body = io.NopCloser(strings.NewReader(`{"sandboxID":"box","envdVersion":"0.11.0","envdAccessToken":"fixture"}`))
			case "/sandboxes/box/timeout":
			case "/sandboxes/box/refreshes":
				var body struct{ Duration int }
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					return nil, err
				}
				windowsMu.Lock()
				windows = append(windows, body.Duration)
				windowsMu.Unlock()
			default:
				return nil, fmt.Errorf("unexpected E2B path %s", r.URL.Path)
			}
			return response, nil
		})}
		config := Config{APIKey: "fixture", BaseURL: "https://fixture.test", APIVersion: "v1", WorkDirectory: "/workspace",
			ProjectLeases: &ProjectLeases{}}
		provider, err := New(config, client, store.E2B)
		if err != nil {
			t.Fatal(err)
		}
		ctx := t.Context()
		spec := sandbox.Spec{OwnerID: "owner", ProjectID: "project", Policy: sandbox.Shared}
		terminal, err := provider.Acquire(ctx, spec)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = terminal.Close(ctx) }()
		checkRenewals := func(after time.Duration, want ...int) {
			t.Helper()
			time.Sleep(after)
			synctest.Wait()
			windowsMu.Lock()
			got := windows
			windows = nil
			windowsMu.Unlock()
			if !slices.Equal(got, want) {
				t.Fatalf("renewed with windows %v, want %v", got, want)
			}
		}
		key := provider.leaseKey(spec)
		box := provider.leases.warmBox(key, "box", awakeWindow)
		if box == nil {
			t.Fatal("created sandbox was not cached")
		}
		checkRenewals(renewEvery+time.Millisecond, 300)
		checkRenewals(renewEvery, 300)
		if provider.leases.warmBox(key, "box", awakeWindow) != box {
			t.Fatal("renewal did not keep the created sandbox handle warm")
		}
		updated := provider.WithIdleTimeout(sandbox.IdleTimeout{After: 3 * time.Second})
		inspector, err := updated.OpenProject(ctx, spec)
		if err != nil {
			t.Fatal(err)
		}
		if err := inspector.Close(ctx); err != nil {
			t.Fatal(err)
		}
		checkRenewals(2*time.Second+time.Millisecond, 3, 3)
		turn, err := updated.Acquire(ctx, spec)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = turn.Close(ctx) }()
		checkRenewals(time.Second+time.Millisecond, 3)
		if err := turn.Close(ctx); err != nil {
			t.Fatal(err)
		}
		checkRenewals(time.Second+time.Millisecond, 3)
		config.Timeout = 6 * time.Second
		reloaded, err := New(config, client, store.E2B)
		if err != nil {
			t.Fatal(err)
		}
		inspector, err = reloaded.OpenProject(ctx, spec)
		if err != nil {
			t.Fatal(err)
		}
		if err := inspector.Close(ctx); err != nil {
			t.Fatal(err)
		}
		checkRenewals(2*time.Second+time.Millisecond, 6)
		if err := terminal.Close(ctx); err != nil {
			t.Fatal(err)
		}
		checkRenewals(renewEvery)
	})
}

func TestProjectReadsOverlapEachOtherAndRenewal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := openStore(t)
		seedWorkspaceOwner(t, store, "owner", "project")
		renewing, finishRenewal := make(chan struct{}, 1), make(chan struct{})
		connecting, finishConnect := make(chan struct{}, 2), make(chan struct{})
		defer close(finishRenewal)
		defer close(finishConnect)
		client := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
			response := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}
			switch r.URL.Path {
			case "/sandboxes/box/refreshes":
				renewing <- struct{}{}
				select {
				case <-finishRenewal:
				case <-r.Context().Done():
					return nil, r.Context().Err()
				}
				response.StatusCode = http.StatusNoContent
				return response, nil
			case "/sandboxes":
				response.StatusCode = http.StatusCreated
			case "/sandboxes/box/connect":
				connecting <- struct{}{}
				<-finishConnect
			default:
				return nil, fmt.Errorf("unexpected E2B path %s", r.URL.Path)
			}
			response.Header.Set("Content-Type", "application/json")
			response.Body = io.NopCloser(strings.NewReader(`{"sandboxID":"box","envdVersion":"0.11.0","envdAccessToken":"fixture"}`))
			return response, nil
		})}
		provider, err := New(Config{APIKey: "fixture", BaseURL: "https://fixture.test", APIVersion: "v1",
			WorkDirectory: "/workspace"}, client, store.E2B)
		if err != nil {
			t.Fatal(err)
		}
		ctx := t.Context()
		spec := sandbox.Spec{OwnerID: "owner", ProjectID: "project", Policy: sandbox.Shared}
		active, err := provider.Acquire(ctx, spec)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = active.Close(ctx) }()
		time.Sleep(renewEvery + time.Millisecond)
		synctest.Wait()
		if len(renewing) != 1 {
			t.Fatal("active workspace did not start renewing")
		}
		for range 2 {
			go func() {
				ws, err := provider.OpenProject(ctx, spec)
				if err != nil {
					t.Errorf("open project: %v", err)
					return
				}
				_ = ws.Close(ctx)
			}()
		}
		synctest.Wait()
		if len(connecting) != 2 {
			t.Fatalf("only %d workspace reads reached E2B during renewal", len(connecting))
		}
	})
}

type leaseTestWorkspace struct{ sandbox.Workspace }

func (leaseTestWorkspace) Close(context.Context) error { return nil }

func TestActiveWorkspaceRenewsUntilClosed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		workspace := projectWorkspace{
			Workspace: leaseTestWorkspace{},
			box:       &sdk.Sandbox{ID: "box"},
			refresh: func(ctx context.Context, window time.Duration) error {
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) != apiTimeout || window != awakeWindow {
					t.Errorf("renewal deadline %v or window %v is incorrect", deadline, window)
				}
				if calls.Add(1) == 6 {
					<-ctx.Done()
					return ctx.Err()
				}
				return nil
			},
		}
		var leases ProjectLeases
		leases.retain(t.Context(), leaseKey{}, &workspace, awakeWindow)
		time.Sleep(6*renewEvery + time.Second)
		synctest.Wait()
		if got := calls.Load(); got != 6 {
			t.Errorf("renewed %d times in six minutes, want 6", got)
		}
		if err := workspace.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * renewEvery)
		if got := calls.Load(); got != 6 {
			t.Errorf("closed workspace continued renewing: %d calls", got)
		}
	})
}

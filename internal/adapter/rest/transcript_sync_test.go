package rest

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/adapter/sessiontransfer/sessionpb"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/timing"
)

func TestTranscriptSyncTag(t *testing.T) {
	repo, router := restFixture(t)
	ctx := t.Context()
	const owner = "alice"
	const tagHeader = "X-Shinona-Sync-Tag"
	created := decode[sessionSummary](t, perform(t, router, owner, "POST", "/sessions", map[string]string{}, 201))
	path := "/sessions/" + created.ID + "/transcript"

	var recorder *timing.Recorder
	traced := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		ctx, metrics := timing.WithRecorder(req.Context())
		recorder = metrics
		router.ServeHTTP(w, req.WithContext(ctx))
	})
	requireTag := func(response *httptest.ResponseRecorder) string {
		t.Helper()
		tag := response.Header().Get(tagHeader)
		if tag == "" {
			t.Fatal("missing sync tag")
		}
		return tag
	}

	req := &sessionpb.TranscriptSyncRequest{IncludeEarlierTurn: true}
	assertUnchanged := func(tag string) {
		t.Helper()
		response := performTranscriptSync(t, traced, owner, created.ID, req, 204, tagHeader, tag, "Accept-Encoding", "zstd")
		if response.Body.Len() != 0 || response.Header().Get("Cache-Control") != "private, no-store" ||
			response.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("unexpected unchanged response: %v, %d bytes", response.Header(), response.Body.Len())
		}
		for _, name := range []string{"Content-Type", "Content-Length", "Content-Encoding", "Vary", tagHeader} {
			if value := response.Header().Get(name); value != "" {
				t.Errorf("unexpected %s on unchanged response: %q", name, value)
			}
		}
		dbCalls := 0
		for _, metric := range recorder.Metrics() {
			switch metric.Name {
			case "sqlite", "mysql", "postgres":
				dbCalls += metric.Calls
			case "transcript_load", "sandbox_settings", "transcript_json":
				t.Errorf("unexpected phase on unchanged response: %s", metric.Name)
			}
		}
		if dbCalls != 1 {
			t.Fatalf("unchanged response used %d database queries: %+v", dbCalls, recorder.Metrics())
		}
	}

	tag := requireTag(perform(t, router, owner, "GET", path, nil, 200))
	assertUnchanged(tag)
	cached := perform(t, traced, owner, "GET", path, nil, 200)
	if got := requireTag(cached); got != tag {
		t.Fatalf("cached page tag = %q, want %q", got, tag)
	}
	if !slices.ContainsFunc(recorder.Metrics(), func(metric timing.Metric) bool {
		return metric.Name == "transcript_response_cache_hit"
	}) {
		t.Fatal("expected second GET to hit the response cache")
	}
	for _, query := range []string{"?beforeSequence=1", "?paged=false"} {
		if response := perform(t, router, owner, "GET", path+query, nil, 200); response.Header().Get(tagHeader) != "" {
			t.Errorf("GET %s emitted a latest-page tag", query)
		}
	}
	performTranscriptSync(t, router, owner, created.ID, req, 200, tagHeader, "unmatched")
	if got := requireTag(performTranscriptSync(t, router, owner, created.ID, req, 200)); got != tag {
		t.Fatalf("sync tag without validator = %q, want %q", got, tag)
	}
	req.IncludeEarlierTurn = false
	if got := requireTag(performTranscriptSync(t, router, owner, created.ID, req, 200, tagHeader, tag)); got == tag {
		t.Fatal("include_earlier_turn did not change the tag")
	}
	req.IncludeEarlierTurn = true

	now := time.Now().UTC().Truncate(time.Microsecond)
	enqueue := func(id string, status run.Status) error {
		_, err := repo.Conversations.Enqueue(ctx, run.Run{
			ID: id, OwnerID: owner, SessionID: created.ID, Prompt: id, Status: status, CreatedAt: now, UpdatedAt: now,
		}, "first prompt", true)
		return err
	}
	check := func(name string, mutate func() error) *sessionpb.TranscriptSyncResponse {
		t.Helper()
		if err := mutate(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		response := performTranscriptSync(t, router, owner, created.ID, req, 200, tagHeader, tag)
		next := requireTag(response)
		if next == tag {
			t.Fatalf("%s did not change the tag", name)
		}
		tag = next
		reply := decodeTranscriptSync(t, response)
		req.KnownTurns = knownTurnVersions(reply.ChangedTurns...)
		req.RunningRevision = reply.RunningRevision
		assertUnchanged(tag)
		return reply
	}

	check("enqueue", func() error { return enqueue("first", run.Queued) })
	check("claim", func() error {
		_, err := repo.Conversations.ClaimStep(ctx, "first", "worker", now, time.Minute)
		return err
	})
	activePage := perform(t, router, owner, "GET", path, nil, 200)
	if getTag := requireTag(activePage); getTag != tag {
		t.Fatalf("active GET tag = %q, want POST tag %q", getTag, tag)
	}
	check("live progress", func() error {
		return repo.Conversations.SaveLiveProgress(ctx, "first", "worker", []run.TurnPart{{Kind: "text", Text: "working"}},
			run.ContextUsage{})
	})
	check("steering", func() error {
		return repo.Conversations.EnqueueSteering(ctx, owner, created.ID, "first", run.SteeringMessage{ID: "steer", Text: "steer"}, now)
	})
	check("enqueue another turn", func() error { return enqueue("take", run.Queued) })
	check("add a newer queue head", func() error { return enqueue("stop", run.Queued) })
	check("take a non-head queued turn", func() error {
		_, err := repo.Conversations.TakeQueued(ctx, owner, created.ID, "take", now)
		return err
	})
	check("stop queued turn", func() error {
		return repo.Conversations.RequestStop(ctx, owner, created.ID, "stop", now)
	})
	check("enqueue for steering", func() error { return enqueue("queued-steer", run.Queued) })
	check("steer queued turn", func() error {
		return repo.Conversations.SteerQueued(ctx, owner, created.ID, "queued-steer", "first", now)
	})
	check("deliver steering", func() error {
		got, err := repo.Conversations.DrainLeasedSteering(ctx, "first", "worker")
		if err == nil && !slices.Equal(got, []string{"steer", "queued-steer"}) {
			t.Fatalf("steering delivery = %v", got)
		}
		return err
	})
	idle := check("complete", func() error {
		return repo.Conversations.CompleteStep(ctx, "first", "worker", run.Completion{Status: run.Succeeded, UpdatedAt: now})
	})
	if idle.GetStopCode() != sessionpb.TranscriptStopCode_TRANSCRIPT_STOP_IDLE {
		t.Fatalf("completion did not stop polling: %v", idle.GetStopCode())
	}
	check("title and pin", func() error {
		_, err := repo.Conversations.UpdateSession(ctx, owner, created.ID, run.SessionChanges{Title: new("new title"), Pinned: new(true)})
		return err
	})
	check("read marker", func() error {
		return repo.Conversations.MarkSessionRead(ctx, owner, created.ID, 3, "stop")
	})
	check("sandbox policy", func() error { return repo.Settings.SetPolicy(ctx, owner, sandbox.Shared) })

	if err := repo.Conversations.ArchiveSession(ctx, owner, created.ID, now); err != nil {
		t.Fatal(err)
	}
	gone := performTranscriptSync(t, router, owner, created.ID, req, 200, tagHeader, tag)
	if got := decodeTranscriptSync(t, gone).GetStopCode(); got != sessionpb.TranscriptStopCode_TRANSCRIPT_STOP_NOT_FOUND {
		t.Fatalf("archived session sync returned %v", got)
	}
	for _, response := range []*httptest.ResponseRecorder{gone, perform(t, router, owner, "GET", path, nil, 200)} {
		if value := response.Header().Get(tagHeader); value != "" {
			t.Errorf("archived session emitted tag %q", value)
		}
	}
}

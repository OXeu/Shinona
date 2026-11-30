package rest

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/adapter/sessiontransfer/sessionpb"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/timing"
)

func TestTranscriptRequestQueryCounts(t *testing.T) {
	repo, router := restFixture(t)
	ctx := t.Context()
	const owner = "alice"
	session := decode[sessionSummary](t, perform(t, router, owner, http.MethodPost, "/sessions", map[string]string{}, 201))
	path := "/sessions/" + session.ID + "/transcript"
	newRouter := func() http.Handler {
		fresh := gin.New()
		service := fixtureService(repo.RunStores())
		Register(fresh.Group(Prefix), service, fixtureApplication{}, slog.New(slog.DiscardHandler), DefaultConfig())
		return fresh
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	appendTurn := func(id string, status run.Status, at time.Time) {
		t.Helper()
		_, err := repo.Conversations.Enqueue(ctx, run.Run{
			ID: id, OwnerID: owner, SessionID: session.ID, Prompt: id, Status: status, CreatedAt: at, UpdatedAt: at,
		}, "First prompt", true)
		if err != nil {
			t.Fatal(err)
		}
	}
	var metrics *timing.Recorder
	trace := func(handler http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, recorder := timing.WithRecorder(r.Context())
			metrics = recorder
			handler.ServeHTTP(w, r.WithContext(ctx))
		})
	}
	get := func(handler http.Handler) *httptest.ResponseRecorder {
		t.Helper()
		return perform(t, trace(handler), owner, http.MethodGet, path, nil, 200)
	}
	post := func(handler http.Handler, request *sessionpb.TranscriptSyncRequest, status int, tag string) *httptest.ResponseRecorder {
		t.Helper()
		return performTranscriptSync(t, trace(handler), owner, session.ID, request, status, transcriptSyncTagHeader, tag)
	}
	check := func(scenario string, wantCalls int, phase string) {
		t.Helper()
		values := metrics.Metrics()
		calls := 0
		for _, metric := range values {
			switch metric.Name {
			case "sqlite", "mysql", "postgres":
				calls += metric.Calls
			}
		}
		if calls != wantCalls {
			t.Errorf("%s: %d SQL statements, want %d: %+v", scenario, calls, wantCalls, values)
		}
		if phase != "" && !slices.ContainsFunc(values, func(metric timing.Metric) bool { return metric.Name == phase }) {
			t.Errorf("%s: missing %q in %+v", scenario, phase, values)
		}
	}
	request := &sessionpb.TranscriptSyncRequest{IncludeEarlierTurn: true}
	appendTurn("completed", run.Succeeded, now)
	first := get(router)
	tag := first.Header().Get(transcriptSyncTagHeader)
	if tag == "" || len(decodeTranscript(t, first).GetTurns()) != 1 {
		t.Fatal("cold GET did not return the session and its validator")
	}
	check("cold idle GET", 2, "transcript_load")
	get(router)
	check("encoded response cache hit", 1, "transcript_response_cache_hit")
	get(newRouter())
	check("decoded latest page cache hit", 1, "transcript_cache_hit")
	post(router, request, 204, tag)
	check("unchanged POST", 1, "")
	request.KnownTurns = []*sessionpb.TurnVersion{{
		Id: "completed", UpdatedAt: now.Format(time.RFC3339Nano), Status: string(run.Succeeded),
	}}

	appendTurn("second", run.Succeeded, now.Add(time.Second))
	updated := post(router, request, 200, tag)
	check("cold idle incremental POST", 3, "transcript_load")
	assertTranscriptChangedTurn(t, updated, "second")
	get(router)
	updated = post(router, request, 200, tag)
	check("cached idle incremental POST", 1, "transcript_cache_hit")
	assertTranscriptChangedTurn(t, updated, "second")

	appendTurn("live", run.Running, now.Add(2*time.Second))
	live := get(router)
	check("active GET", 3, "transcript_load")
	page := decodeTranscript(t, live)
	if page.GetRunningRevision() == "" || len(page.GetTurns()) != 3 {
		t.Fatalf("active GET returned %+v", page)
	}
	request.KnownTurns = append(request.KnownTurns, &sessionpb.TurnVersion{
		Id: "second", UpdatedAt: now.Add(time.Second).Format(time.RFC3339Nano), Status: string(run.Succeeded),
	})
	request.RunningRevision = page.GetRunningRevision()
	parts := []run.TurnPart{{Kind: "text", Text: "progress"}}
	if err := repo.Conversations.SaveLiveProgress(ctx, "live", "", parts, run.ContextUsage{}); err != nil {
		t.Fatal(err)
	}
	live = post(router, request, 200, live.Header().Get(transcriptSyncTagHeader))
	check("active running POST", 4, "transcript_load")
	assertTranscriptChangedTurn(t, live, "live")
	if got := decodeTranscriptSync(t, live).GetRunningRevision(); got == "" || got == request.RunningRevision {
		t.Fatalf("active sync revision = %q, previous %q", got, request.RunningRevision)
	}
}

func assertTranscriptChangedTurn(t *testing.T, response *httptest.ResponseRecorder, id string) {
	t.Helper()
	reply := decodeTranscriptSync(t, response)
	if changed := reply.GetChangedTurns(); len(changed) != 1 || changed[0].GetId() != id {
		t.Fatalf("changed turns = %v, want %q", changed, id)
	}
}

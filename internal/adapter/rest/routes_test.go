package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/klauspost/compress/zstd"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/OXeu/shinona/internal/adapter/demo"
	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/adapter/sessiontransfer/sessionpb"
	"github.com/OXeu/shinona/internal/adapter/sqlstore"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/timing"
)

func fixtureSettings() Settings {
	return Settings{Model: fixtureModels{}}
}

type fixtureModels struct{ ModelSettings }

func (fixtureModels) ComposerOptions(context.Context) (ComposerOptions, error) {
	return ComposerOptions{Models: []ModelInfo{}, MCPServers: []string{}}, nil
}

func restFixture(t *testing.T) (*sqlstore.Database, *gin.Engine) {
	t.Helper()
	return restFixtureWithConfig(t, DefaultConfig())
}

func restFixtureWithConfig(t *testing.T, config Config) (*sqlstore.Database, *gin.Engine) {
	t.Helper()
	repo, err := sqlstore.Open(t.Context(), dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	for _, id := range []string{"alice", "bob"} {
		if _, err := repo.Accounts.OAuthUser(t.Context(), auth.Identity{Issuer: "https://fixture.example.test", Subject: id, Email: id + "@example.test"}, id); err != nil {
			t.Fatal(err)
		}
	}
	router := gin.New()
	Register(router.Group(Prefix), fixtureService(repo.RunStores()), fixtureSettings(), slog.New(slog.DiscardHandler), config)
	return repo, router
}

func fixtureService(stores run.ServiceStores) *run.Service {
	resolve := func(context.Context, string, string) (run.Target, error) {
		return run.Target{Name: "demo", Provider: demo.Provider{}, ResolveAgent: func(context.Context, string) (run.Agent, error) {
			return demo.Agent{}, nil
		}}, nil
	}
	return run.NewService(stores, resolve, uuid.NewString, &run.Controls{}, nil, run.DefaultWorkspaceTimeouts())
}

func perform(t *testing.T, handler http.Handler, owner, method, path string, body any, want int) *httptest.ResponseRecorder {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	request := httptest.NewRequestWithContext(auth.WithUser(t.Context(), auth.User{ID: owner}), method, Prefix+path, bytes.NewReader(raw))
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	return serve(t, handler, request, want)
}

func serve(t *testing.T, handler http.Handler, request *http.Request, want int) *httptest.ResponseRecorder {
	t.Helper()
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != want {
		t.Fatalf("%s %s = %d, want %d: %s", request.Method, request.URL, response.Code, want, response.Body)
	}
	return response
}

func decode[T any](t *testing.T, response *httptest.ResponseRecorder) T {
	t.Helper()
	var result T
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func decodeTranscript(t *testing.T, response *httptest.ResponseRecorder) *sessionpb.TranscriptPage {
	t.Helper()
	if got := response.Header().Get("Content-Type"); got != httpserver.ProtobufMediaType {
		t.Fatalf("transcript content type = %s", got)
	}
	var page sessionpb.TranscriptPage
	if err := proto.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if !page.Complete || page.SandboxSettings == nil {
		t.Fatalf("incomplete transcript: %v", &page)
	}
	return &page
}

func checkTranscriptCompletion(t *testing.T, body []byte, marker proto.Message, partial interface {
	proto.Message
	GetComplete() bool
}) {
	t.Helper()
	end, err := proto.Marshal(marker)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasSuffix(body, end) {
		t.Fatal("response does not end with the completion field")
	}
	for offset := 0; offset < len(body); {
		_, _, size := protowire.ConsumeField(body[offset:])
		if size <= 0 {
			t.Fatalf("invalid response field at byte %d: %v", offset, protowire.ParseError(size))
		}
		offset += size
		if offset == len(body) {
			break
		}
		// A response cut at a field boundary can still decode as valid Protobuf.
		if err := proto.Unmarshal(body[:offset], partial); err != nil || partial.GetComplete() {
			t.Fatalf("response prefix at byte %d: complete=%t, err=%v", offset, partial.GetComplete(), err)
		}
	}
}

func checkCode(t *testing.T, response *httptest.ResponseRecorder, want string) {
	t.Helper()
	if got := response.Header().Get("X-Shinona-Error-Code"); got != want {
		t.Fatalf("error code = %s, want %s: %s", got, want, response.Body)
	}
}

func TestConversationLifecycleAndOwnership(t *testing.T) {
	repo, router := restFixture(t)
	created := decode[sessionSummary](t, perform(t, router, "alice", "POST", "/sessions", map[string]string{}, 201))
	if created.ID == "" || !created.DefaultTitle {
		t.Fatalf("created = %+v", created)
	}
	path := "/sessions/" + created.ID
	settings := decode[sandboxSettings](t, perform(t, router, "alice", "PUT", "/settings/sandbox/policy", map[string]string{"policy": "SHARED"}, 200))
	other := decode[sandboxSettings](t, perform(t, router, "bob", "GET", "/settings/sandbox", nil, 200))
	if settings.Selected == nil || *settings.Selected != sandbox.Shared || other.Selected == nil || *other.Selected != sandbox.Fresh {
		t.Fatalf("incorrect account policies: %+v, %+v", settings, other)
	}
	body := map[string]any{"prompt": "first prompt", "payload": map[string]bool{"arrowJs": true}}
	checkCode(t, perform(t, router, "bob", "POST", path+"/turns", body, 404), "SESSION_NOT_FOUND")
	first := decode[turnResponse](t, perform(t, router, "alice", "POST", path+"/turns", body, 202))
	if first.Status != run.Queued || first.Policy == nil || *first.Policy != sandbox.Shared {
		t.Fatalf("unexpected submitted turn: %+v", first)
	}
	queuedPage := decodeTranscript(t, perform(t, router, "alice", "GET", path+"/transcript", nil, 200))
	if queuedPage.GetStopCode() != sessionpb.TranscriptStopCode_TRANSCRIPT_STOP_NONE || queuedPage.GetRunningRevision() != "" {
		t.Fatalf("unexpected queued stop code or revision: %+v", queuedPage)
	}
	checkCode(t, perform(t, router, "alice", "POST", path+"/turns", body, 409), "ACTIVE_TURN")
	now := time.Now().UTC()
	if _, err := repo.Conversations.ClaimStep(t.Context(), "", "test-worker", now, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := repo.Conversations.CompleteStep(t.Context(), first.ID, "test-worker", run.Completion{Status: run.Succeeded, UpdatedAt: now,
		Result: run.Result{Output: "complete", Parts: []run.TurnPart{{Kind: "thinking", Text: "Review the request."}}}}); err != nil {
		t.Fatal(err)
	}
	response := perform(t, router, "alice", "GET", path+"/transcript", nil, 200)
	page := decodeTranscript(t, response)
	if page.Session == nil || page.Session.Title != "first prompt" || page.Session.DefaultTitle || page.Session.TurnCount != 1 ||
		!page.GetLastOptions().GetArrowJs() || len(page.Turns) != 1 || page.Turns[0].StartedAt == nil ||
		len(page.Turns[0].Parts) != 1 || page.Turns[0].Parts[0].Text != "Review the request." ||
		page.GetStopCode() != sessionpb.TranscriptStopCode_TRANSCRIPT_STOP_IDLE || page.GetRunningRevision() != "" {
		t.Fatalf("unexpected transcript: %v", page)
	}
	hidden := decodeTranscript(t, perform(t, router, "bob", "GET", path+"/transcript", nil, 200))
	if hidden.Session != nil || hidden.GetStopCode() != sessionpb.TranscriptStopCode_TRANSCRIPT_STOP_NOT_FOUND {
		t.Fatalf("another account received the transcript: %+v", hidden)
	}
	named := decode[sessionSummary](t, perform(t, router, "alice", "PATCH", path, map[string]string{"title": "Named session"}, 200))
	if named.DefaultTitle || named.Title != "Named session" {
		t.Fatalf("rename session: %+v", named)
	}
	renamed := decodeTranscript(t, perform(t, router, "alice", "GET", path+"/transcript", nil, 200))
	if renamed.Session == nil || renamed.Session.Title != "Named session" || len(renamed.Turns) != 1 {
		t.Fatalf("transcript reused an old session summary: %+v", renamed)
	}
	perform(t, router, "alice", "POST", path+"/turns/"+first.ID+"/revert", map[string]string{"expectedHeadId": first.ID}, 200)
	reverted := decodeTranscript(t, perform(t, router, "alice", "GET", path+"/transcript", nil, 200))
	if reverted.Session == nil || len(reverted.Turns) != 0 || reverted.Session.TurnCount != 0 ||
		reverted.GetStopCode() != sessionpb.TranscriptStopCode_TRANSCRIPT_STOP_IDLE {
		t.Fatalf("encoded cache retained a reverted turn: %+v", reverted)
	}
	perform(t, router, "alice", "DELETE", path, nil, 204)
	archivedPage := decodeTranscript(t, perform(t, router, "alice", "GET", path+"/transcript", nil, 200))
	if archivedPage.Session != nil || archivedPage.GetStopCode() != sessionpb.TranscriptStopCode_TRANSCRIPT_STOP_NOT_FOUND {
		t.Fatalf("archived transcript returned %+v", archivedPage)
	}
}

func TestComposerDefaultsAreAccountScopedAndValidated(t *testing.T) {
	_, router := restFixture(t)
	read := func(owner string) *run.ComposerDefaults {
		return decode[ComposerOptions](t, perform(t, router, owner, "GET", "/composer/options", nil, 200)).Defaults
	}
	if read("alice") != nil {
		t.Fatal("a new account has saved defaults")
	}
	want := run.ComposerDefaults{Model: "fixture-model", Permission: "READ_ONLY", Thinking: "high"}
	saved := decode[run.ComposerDefaults](t, perform(t, router, "alice", "PUT", "/composer/defaults", want, 200))
	if saved != want {
		t.Fatalf("saved = %+v, want %+v", saved, want)
	}
	invalid := want
	invalid.Thinking = "unknown"
	checkCode(t, perform(t, router, "alice", "PUT", "/composer/defaults", invalid, 400), "INVALID_COMPOSER_OPTIONS")
	if got := read("alice"); got == nil || *got != want || read("bob") != nil {
		t.Fatalf("incorrectly persisted defaults: %+v", got)
	}
}

func TestProjectSessionsAndOwnership(t *testing.T) {
	_, router := restFixture(t)
	project := decode[projectResponse](t, perform(t, router, "alice", "POST", "/projects", map[string]string{"name": " Website  refresh "}, 201))
	if project.ID == "" || project.Name != "Website refresh" {
		t.Fatalf("created project: %+v", project)
	}
	checkCode(t, perform(t, router, "alice", "POST", "/projects", map[string]string{"name": project.Name}, 409), "PROJECT_NAME_EXISTS")
	checkCode(t, perform(t, router, "alice", "POST", "/projects", map[string]string{"name": "  "}, 400), "INVALID_PROJECT_NAME")

	projectArg := map[string]string{"projectId": project.ID}
	checkCode(t, perform(t, router, "bob", "POST", "/sessions", projectArg, 404), "PROJECT_NOT_FOUND")
	local := decode[sessionSummary](t, perform(t, router, "alice", "POST", "/sessions", map[string]string{}, 201))
	assigned := decode[sessionSummary](t, perform(t, router, "alice", "POST", "/sessions", projectArg, 201))
	all := decode[sessionsResponse](t, perform(t, router, "alice", "GET", "/sessions", nil, 200))
	if len(all.Projects) != 1 || all.Projects[0] != project || len(all.Sessions) != 2 ||
		local.ProjectID != nil || assigned.ProjectID == nil || *assigned.ProjectID != project.ID {
		t.Fatalf("list sessions: %+v", all)
	}
	for _, fixture := range []struct{ projectID, sessionID string }{{"", local.ID}, {project.ID, assigned.ID}} {
		path := "/sessions?projectId=" + url.QueryEscape(fixture.projectID)
		filtered := decode[sessionsResponse](t, perform(t, router, "alice", "GET", path, nil, 200))
		if len(filtered.Sessions) != 1 || filtered.Sessions[0].ID != fixture.sessionID {
			t.Fatalf("filter %q: %+v", fixture.projectID, filtered)
		}
		hidden := decode[sessionsResponse](t, perform(t, router, "bob", "GET", path, nil, 200))
		if len(hidden.Sessions) != 0 || len(hidden.Projects) != 0 {
			t.Fatalf("cross-account list: %+v", hidden)
		}
	}
	path := "/projects/" + project.ID
	name := map[string]string{"name": "Documentation refresh"}
	checkCode(t, perform(t, router, "bob", "PATCH", path, name, 404), "PROJECT_NOT_FOUND")
	if renamed := decode[projectResponse](t, perform(t, router, "alice", "PATCH", path, name, 200)); renamed.Name != name["name"] {
		t.Fatalf("project rename: %+v", renamed)
	}
	checkCode(t, performPeek(t, router, "bob", "DELETE", path, nil, 404), "PROJECT_NOT_FOUND")
	performPeek(t, router, "alice", "DELETE", path, nil, 204)
	moved := decode[sessionsResponse](t, perform(t, router, "alice", "GET", "/sessions?projectId=", nil, 200))
	if len(moved.Projects) != 0 || len(moved.Sessions) != 2 {
		t.Fatalf("sessions did not move to the default project: %+v", moved)
	}
}

func TestTranscriptPaginationAndHTTPCompression(t *testing.T) {
	repo, router := restFixture(t)
	now := time.Now().UTC()
	if err := repo.Conversations.CreateSession(t.Context(), run.Session{ID: "history", OwnerID: "alice", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for i := range run.TranscriptPageSize + 1 {
		id := fmt.Sprintf("turn-%d", i+1)
		item := run.Run{ID: id, OwnerID: "alice", SessionID: "history", Status: run.Queued, CreatedAt: now, UpdatedAt: now}
		if _, err := repo.Conversations.Enqueue(t.Context(), item, "History", false); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.Conversations.ClaimStep(t.Context(), "", "test-worker", now, time.Hour); err != nil {
			t.Fatal(err)
		}
		turn := run.Result{Output: strings.Repeat("history result\n", 500)}
		if err := repo.Conversations.CompleteStep(t.Context(), id, "test-worker", run.Completion{Result: turn, Status: run.Succeeded, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	const path = "/sessions/history/transcript"
	latestResponse := perform(t, router, "alice", "GET", path, nil, 200)
	latest := decodeTranscript(t, latestResponse)
	if latest.GetSession().GetTurnCount() != run.TranscriptPageSize+1 || len(latest.Turns) != run.TranscriptPageSize ||
		latest.Turns[0].Sequence != 2 || latest.NextBeforeSequence != 2 {
		t.Fatalf("latest page: %+v", latest)
	}
	rawPage := latestResponse.Body.Bytes()
	if got := latestResponse.Header().Get("Content-Length"); got != fmt.Sprint(len(rawPage)) {
		t.Fatalf("unexpected uncompressed page length: %s, body has %d bytes", got, len(rawPage))
	}
	checkTranscriptCompletion(t, rawPage, &sessionpb.TranscriptPage{Complete: true}, &sessionpb.TranscriptPage{})
	ctx, recorder := timing.WithRecorder(auth.WithUser(t.Context(), auth.User{ID: "alice"}))
	request := httptest.NewRequestWithContext(ctx, http.MethodGet, Prefix+path, nil)
	cached := decodeTranscript(t, serve(t, router, request, 200))
	if !proto.Equal(cached, latest) || !slices.ContainsFunc(recorder.Metrics(), func(metric timing.Metric) bool {
		return metric.Name == "transcript_response_cache_hit"
	}) {
		t.Fatalf("latest stable page did not return its cached representation: %+v", recorder.Metrics())
	}
	older := decodeTranscript(t, perform(t, router, "alice", "GET", path+"?beforeSequence=2", nil, 200))
	if len(older.Turns) != 1 || older.Turns[0].Sequence != 1 || older.NextBeforeSequence != 0 {
		t.Fatalf("older page: %+v", older)
	}
	checkCode(t, perform(t, router, "alice", "GET", path+"?paged=false&beforeSequence=2", nil, 400), "INVALID_TRANSCRIPT_CURSOR")

	plain := perform(t, router, "alice", "GET", path+"?paged=false", nil, 200)
	full := decodeTranscriptExport(t, plain, sessionpb.TranscriptExportEnd_NONE)
	if len(full) != run.TranscriptPageSize+3 || full[0].GetHeader().GetTurnCount() != run.TranscriptPageSize+1 ||
		full[1].GetTurn().GetSequence() != 1 || full[len(full)-2].GetTurn().GetSequence() != run.TranscriptPageSize+1 {
		t.Fatalf("full transcript did not return all %d turns in sequence", run.TranscriptPageSize+1)
	}
	for _, encoding := range []string{"br, zstd", "gzip", "zstd;q=0, *;q=1"} {
		request := httptest.NewRequestWithContext(auth.WithUser(t.Context(), auth.User{ID: "alice"}), http.MethodGet, Prefix+path+"?paged=false", nil)
		request.Header.Set("Accept-Encoding", encoding)
		got := serve(t, router, request, 200)
		if !slices.Equal(got.Header().Values("Vary"), []string{"Accept-Encoding"}) {
			t.Fatalf("unexpected Vary: %+v", got.Header())
		}
		raw := got.Body.Bytes()
		if encoding == "br, zstd" {
			if got.Header().Get("Content-Encoding") != "zstd" {
				t.Fatal("response did not use HTTP Zstandard")
			}
			reader, err := zstd.NewReader(nil, zstd.WithDecoderMaxWindow(8<<20))
			if err != nil {
				t.Fatal(err)
			}
			raw, err = reader.DecodeAll(raw, nil)
			reader.Close()
			if err != nil {
				t.Fatal(err)
			}
		} else if got.Header().Get("Content-Encoding") != "" {
			t.Fatal("an explicitly rejected encoding was used")
		}
		if !bytes.Equal(raw, plain.Body.Bytes()) {
			t.Fatal("compression changed the Protobuf representation")
		}
	}
	// Neither another session's write nor project metadata changes affect this transcript.
	perform(t, router, "alice", "POST", "/sessions", map[string]string{}, 201)
	perform(t, router, "alice", "POST", "/projects", map[string]string{"name": "Unrelated"}, 201)

	ctx, recorder = timing.WithRecorder(auth.WithUser(t.Context(), auth.User{ID: "alice"}))
	request = httptest.NewRequestWithContext(ctx, http.MethodGet, Prefix+path, nil)
	if page := decodeTranscript(t, serve(t, router, request, 200)); !proto.Equal(page, latest) ||
		!slices.ContainsFunc(recorder.Metrics(), func(metric timing.Metric) bool { return metric.Name == "transcript_response_cache_hit" }) {
		t.Fatalf("unrelated changes invalidated the paged transcript: %+v", recorder.Metrics())
	}

	ctx, recorder = timing.WithRecorder(auth.WithUser(t.Context(), auth.User{ID: "alice"}))
	request = httptest.NewRequestWithContext(ctx, http.MethodGet, Prefix+path+"?paged=false", nil)
	request.Header.Set("Accept-Encoding", "zstd")
	cachedResponse := serve(t, router, request, 200)
	if cachedResponse.Header().Get("Content-Encoding") != "zstd" ||
		!slices.ContainsFunc(recorder.Metrics(), func(metric timing.Metric) bool {
			return metric.Name == "transcript_response_cache_hit"
		}) {
		t.Fatalf("unrelated changes invalidated the compressed export: %+v", recorder.Metrics())
	}

	perform(t, router, "alice", "PATCH", "/sessions/history", map[string]string{"title": "Renamed history"}, 200)
	renamed := decodeTranscript(t, perform(t, router, "alice", "GET", path, nil, 200))
	if renamed.GetSession().GetTitle() != "Renamed history" {
		t.Fatal("transcript cache served a stale title")
	}
	if _, err := repo.Conversations.RevertTurn(t.Context(), "alice", "history", "turn-31", "turn-31", now); err != nil {
		t.Fatal(err)
	}
	replacement := run.Run{ID: "replacement", OwnerID: "alice", SessionID: "history", Status: run.Queued, CreatedAt: now, UpdatedAt: now}
	if _, err := repo.Conversations.Enqueue(t.Context(), replacement, "History", false); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Conversations.ClaimStep(t.Context(), "", "test-worker", now, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := repo.Conversations.CompleteStep(t.Context(), replacement.ID, "test-worker", run.Completion{Status: run.Succeeded, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	replaced := decodeTranscript(t, perform(t, router, "alice", "GET", path, nil, 200))
	if !proto.Equal(replaced.GetSession(), renamed.GetSession()) || replaced.Turns[len(replaced.Turns)-1].GetId() != replacement.ID {
		t.Fatal("transcript cache served the old head after a replacement with the same summary")
	}
	perform(t, router, "alice", "DELETE", "/sessions/history", nil, http.StatusNoContent)
	archived := decodeTranscriptExport(t, perform(t, router, "alice", "GET", path+"?paged=false", nil, 200), sessionpb.TranscriptExportEnd_NONE)
	if len(archived) != 2 || archived[0].GetHeader().GetSession() != nil {
		t.Fatal("export cache served a transcript after archiving")
	}
}

func TestLatestTranscriptIncludesDisplacedStartedTurnWithoutMovingCursor(t *testing.T) {
	repo, router := restFixture(t)
	ctx := t.Context()
	now := time.Now().UTC()
	const owner, session = "alice", "busy-history"
	if err := repo.Conversations.CreateSession(ctx, run.Session{ID: session, OwnerID: owner, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for i := range run.TranscriptPageSize + 1 {
		id := fmt.Sprintf("busy-turn-%d", i+1)
		if _, err := repo.Conversations.Enqueue(ctx, run.Run{
			ID: id, OwnerID: owner, SessionID: session, Status: run.Queued, CreatedAt: now, UpdatedAt: now,
		}, "Busy", i != 0); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if _, err := repo.Conversations.ClaimStep(ctx, "", "test-worker", now, time.Hour); err != nil {
				t.Fatal(err)
			}
		} else if err := repo.Conversations.RequestStop(ctx, owner, session, id, now); err != nil {
			t.Fatal(err)
		}
	}
	const path = "/sessions/" + session + "/transcript"
	page := decodeTranscript(t, perform(t, router, owner, "GET", path, nil, 200))
	if page.GetEarlierTurn().GetStatus() != string(run.Running) || page.GetEarlierTurn().GetSequence() != 1 ||
		len(page.GetTurns()) != run.TranscriptPageSize || page.GetTurns()[0].GetSequence() != 2 || page.GetNextBeforeSequence() != 2 ||
		page.GetStopCode() != sessionpb.TranscriptStopCode_TRANSCRIPT_STOP_NONE {
		t.Fatalf("latest page lost the running turn or changed its cursor: %v", page)
	}
	older := decodeTranscript(t, perform(t, router, owner, "GET", path+"?beforeSequence=2", nil, 200))
	if older.GetEarlierTurn() != nil || len(older.GetTurns()) != 1 || !proto.Equal(older.GetTurns()[0], page.GetEarlierTurn()) {
		t.Fatalf("older page did not reach the same turn: %v", older)
	}
	if err := repo.Conversations.CompleteStep(ctx, page.EarlierTurn.Id, "test-worker", run.Completion{
		Result: run.Result{Output: "Finished outside the latest page."}, Status: run.Succeeded, UpdatedAt: now.Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	finished := decodeTranscript(t, perform(t, router, owner, "GET", path, nil, 200))
	if finished.GetSession().GetActive() || finished.GetEarlierTurn().GetStatus() != string(run.Succeeded) ||
		finished.GetEarlierTurn().GetOutput() != "Finished outside the latest page." ||
		finished.GetStopCode() != sessionpb.TranscriptStopCode_TRANSCRIPT_STOP_IDLE {
		t.Fatalf("latest page lost the completed reply: %v", finished)
	}
}

func TestTranscriptCacheUsesStateFromTheEncodedSnapshot(t *testing.T) {
	repo, _ := restFixture(t)
	now := time.Now().UTC()
	const owner, id = "alice", "snapshot"
	session := run.Session{ID: id, OwnerID: owner, Title: "Original", CustomTitle: true, CreatedAt: now, UpdatedAt: now}
	if err := repo.Conversations.CreateSession(t.Context(), session); err != nil {
		t.Fatal(err)
	}
	rename := func(title string) {
		t.Helper()
		if _, err := repo.Conversations.UpdateSession(t.Context(), owner, id, run.SessionChanges{Title: &title}); err != nil {
			t.Fatal(err)
		}
	}
	stores := repo.RunStores()
	// Change the summary after the preflight cache lookup, before loading the page.
	stores.Transcripts = changingTranscript{stores.Transcripts, sync.OnceFunc(func() { rename("Changed") })}
	router := gin.New()
	Register(router.Group(Prefix), fixtureService(stores), fixtureSettings(), slog.New(slog.DiscardHandler), DefaultConfig())
	read := func(title string, wantHit bool) {
		t.Helper()
		ctx, recorder := timing.WithRecorder(auth.WithUser(t.Context(), auth.User{ID: owner}))
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, Prefix+"/sessions/"+id+"/transcript", nil)
		page := decodeTranscript(t, serve(t, router, req, 200))
		if got := page.GetSession().GetTitle(); got != title {
			t.Fatalf("title = %q, want %q", got, title)
		}
		if hit := slices.ContainsFunc(recorder.Metrics(), func(metric timing.Metric) bool {
			return metric.Name == "transcript_response_cache_hit"
		}); hit != wantHit {
			t.Fatalf("cache hit for %q = %t, want %t", title, hit, wantHit)
		}
	}
	read("Changed", false)
	read("Changed", true)
	rename("Original")
	read("Original", false)
}

func TestTranscriptResponsesWorkWithHTTPCachesDisabled(t *testing.T) {
	config := DefaultConfig()
	config.Transcript.ResponseCacheBytes, config.Transcript.TurnCacheBytes = 0, 0
	repo, router := restFixtureWithConfig(t, config)
	session := decode[sessionSummary](t, perform(t, router, "alice", http.MethodPost, "/sessions", map[string]string{}, 201))
	path := "/sessions/" + session.ID
	turn := decode[turnResponse](t, perform(t, router, "alice", http.MethodPost, path+"/turns", map[string]string{"prompt": "Run a turn."}, 202))
	now := time.Now().UTC()
	if _, err := repo.Conversations.ClaimStep(t.Context(), "", "test-worker", now, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := repo.Conversations.CompleteStep(t.Context(), turn.ID, "test-worker", run.Completion{Status: run.Succeeded, UpdatedAt: now,
		Result: run.Result{Output: "Hello"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"/transcript", "/transcript?paged=false"} {
		for range 2 {
			ctx, recorder := timing.WithRecorder(auth.WithUser(t.Context(), auth.User{ID: "alice"}))
			response := serve(t, router, httptest.NewRequestWithContext(ctx, http.MethodGet, Prefix+path+suffix, nil), 200)
			var result *sessionpb.Turn
			if suffix == "/transcript" {
				page := decodeTranscript(t, response)
				if len(page.Turns) != 1 {
					t.Fatalf("disabled cache returned %d turns", len(page.Turns))
				}
				result = page.Turns[0]
			} else {
				frames := decodeTranscriptExport(t, response, sessionpb.TranscriptExportEnd_NONE)
				if len(frames) != 3 {
					t.Fatalf("disabled cache returned %d export frames", len(frames))
				}
				result = frames[1].GetTurn()
			}
			metrics := recorder.Metrics()
			if result.GetOutput() != "Hello" || !slices.ContainsFunc(metrics, func(metric timing.Metric) bool {
				return metric.Name == "transcript_turn_encode"
			}) || slices.ContainsFunc(metrics, func(metric timing.Metric) bool {
				return metric.Name == "transcript_response_cache_hit"
			}) {
				t.Fatalf("uncached response output=%q metrics=%+v", result.GetOutput(), metrics)
			}
		}
	}
}

type changingTranscript struct {
	run.TranscriptRepository
	beforePage func()
}

func (r changingTranscript) TranscriptPage(ctx context.Context, owner, session string, before int) (*run.Transcript, error) {
	r.beforePage()
	return r.TranscriptRepository.TranscriptPage(ctx, owner, session, before)
}

type stalledExports struct {
	run.TranscriptRepository
	entered chan struct{}
}

func (s stalledExports) StreamTranscript(ctx context.Context, _, _ string, _ func(run.TranscriptStream) error) error {
	s.entered <- struct{}{}
	<-ctx.Done()
	return ctx.Err()
}

func TestFullTranscriptQueueAllowsPagedReadsAndCancellation(t *testing.T) {
	repo, _ := restFixture(t)
	stores := repo.RunStores()
	entered := make(chan struct{}, 2)
	stores.Transcripts = stalledExports{stores.Transcripts, entered}
	router := gin.New()
	Register(router.Group(Prefix), fixtureService(stores), fixtureSettings(), slog.New(slog.DiscardHandler),
		Config{Transcript: TranscriptLimits{Exports: 1, Pages: 2}})
	const path = "/sessions/history/transcript"
	ctx, cancel := context.WithCancel(auth.WithUser(t.Context(), auth.User{ID: "alice"}))
	defer cancel()
	full := httptest.NewRequestWithContext(ctx, http.MethodGet, Prefix+path+"?paged=false", nil)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		router.ServeHTTP(httptest.NewRecorder(), full)
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first export did not acquire a slot")
	}

	pagedContext, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	paged := httptest.NewRequestWithContext(pagedContext, http.MethodGet, Prefix+path, nil)
	page := decodeTranscript(t, serve(t, router, paged, http.StatusOK))
	if page.Session != nil {
		t.Fatal("the full queue blocked the paged request")
	}

	waiting, stopWaiting := context.WithTimeout(ctx, 25*time.Millisecond)
	defer stopWaiting()
	second := httptest.NewRequestWithContext(waiting, http.MethodGet, Prefix+path+"?paged=false", nil)
	checkCode(t, serve(t, router, second, http.StatusGatewayTimeout), "TRANSCRIPT_EXPORT_TIMEOUT")
	select {
	case <-entered:
		t.Fatal("the second export entered despite a full queue")
	default:
	}
	cancel()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("the canceled request remained in the full queue")
	}
}

type syncTestAgent struct {
	started chan run.Input
	finish  chan run.Result
}

func (a syncTestAgent) RunStep(ctx context.Context, input run.Input, _ sandbox.Workspace) (run.StepResult, error) {
	a.started <- input
	select {
	case result := <-a.finish:
		return run.StepResult{Outcome: run.StepDone, Result: result}, nil
	case <-ctx.Done():
		return run.StepResult{Outcome: run.StepStopped}, ctx.Err()
	}
}

func decodeTranscriptSync(t *testing.T, response *httptest.ResponseRecorder) *sessionpb.TranscriptSyncResponse {
	t.Helper()
	if got := response.Header().Get("Content-Type"); got != httpserver.ProtobufMediaType {
		t.Fatalf("sync content type = %s", got)
	}
	var syncResponse sessionpb.TranscriptSyncResponse
	if err := proto.Unmarshal(response.Body.Bytes(), &syncResponse); err != nil {
		t.Fatal(err)
	}
	if !syncResponse.Complete || syncResponse.SandboxSettings == nil {
		t.Fatalf("incomplete transcript sync: %v", &syncResponse)
	}
	return &syncResponse
}

func performTranscriptSync(t *testing.T, handler http.Handler, owner, sessionID string,
	req *sessionpb.TranscriptSyncRequest, want int, headers ...string,
) *httptest.ResponseRecorder {
	t.Helper()
	body, err := proto.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequestWithContext(
		auth.WithUser(t.Context(), auth.User{ID: owner}),
		http.MethodPost,
		Prefix+"/sessions/"+sessionID+"/transcript",
		bytes.NewReader(body),
	)
	request.Header.Set("Content-Type", httpserver.ProtobufMediaType)
	for i := 0; i+1 < len(headers); i += 2 {
		request.Header.Set(headers[i], headers[i+1])
	}
	return serve(t, handler, request, want)
}

func knownTurnVersions(turns ...*sessionpb.Turn) []*sessionpb.TurnVersion {
	known := make([]*sessionpb.TurnVersion, 0, len(turns))
	for _, turn := range turns {
		known = append(known, &sessionpb.TurnVersion{
			Id:        turn.GetId(),
			UpdatedAt: turn.GetUpdatedAt(),
			Status:    turn.GetStatus(),
		})
	}
	return known
}

func TestTranscriptSyncIncrementalAndStopCode(t *testing.T) {
	repo, _ := restFixture(t)
	agent := syncTestAgent{started: make(chan run.Input, 4), finish: make(chan run.Result, 4)}
	controls := &run.Controls{}
	resolve := func(context.Context, string, string) (run.Target, error) {
		return run.Target{Name: "demo", Provider: demo.Provider{}, ResolveAgent: func(context.Context, string) (run.Agent, error) {
			return agent, nil
		}}, nil
	}
	stores := repo.RunStores()
	logger := slog.New(slog.DiscardHandler)
	dispatcher := run.NewLocalStepDispatcher(t.Context(), run.StepRunner{Stores: stores, Resolve: resolve, Controls: controls, Logger: logger}, 2)
	dispatcher.Start()
	t.Cleanup(dispatcher.Close)
	stores.Dispatcher = dispatcher
	service := run.NewService(stores, resolve, uuid.NewString, controls, nil, run.DefaultWorkspaceTimeouts())
	t.Cleanup(service.CloseStepSweeps)
	router := gin.New()
	Register(router.Group(Prefix), service, fixtureSettings(), logger, DefaultConfig())

	created := decode[sessionSummary](t, perform(t, router, "alice", "POST", "/sessions", map[string]string{}, 201))
	path := "/sessions/" + created.ID

	// Seed one completed turn first.
	perform(t, router, "alice", "POST", path+"/turns", map[string]any{"prompt": "first turn"}, 202)
	select {
	case <-agent.started:
	case <-time.After(2 * time.Second):
		t.Fatal("first turn did not start")
	}
	agent.finish <- run.Result{Output: "First done."}
	var initial *sessionpb.TranscriptPage
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		initial = decodeTranscript(t, perform(t, router, "alice", "GET", path+"/transcript", nil, 200))
		if initial.GetStopCode() == sessionpb.TranscriptStopCode_TRANSCRIPT_STOP_IDLE {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if initial.GetStopCode() != sessionpb.TranscriptStopCode_TRANSCRIPT_STOP_IDLE || len(initial.Turns) != 1 {
		t.Fatalf("expected settled first turn, got %+v", initial)
	}

	// Empty known_turns sync returns all turns and STOP_IDLE.
	fullSync := decodeTranscriptSync(t, performTranscriptSync(t, router, "alice", created.ID, &sessionpb.TranscriptSyncRequest{}, 200))
	if fullSync.GetStopCode() != sessionpb.TranscriptStopCode_TRANSCRIPT_STOP_IDLE || len(fullSync.ChangedTurns) != 1 ||
		fullSync.GetRunningRevision() != "" || len(fullSync.TurnIds) != 1 {
		t.Fatalf("unexpected idle full sync: %+v", fullSync)
	}

	// Start a second turn and verify running_revision + incremental omission.
	perform(t, router, "alice", "POST", path+"/turns", map[string]any{"prompt": "second turn"}, 202)
	var input run.Input
	select {
	case input = <-agent.started:
	case <-time.After(2 * time.Second):
		t.Fatal("second turn did not start")
	}
	input.OnProgress([]run.TurnPart{{Kind: "text", Text: "Working"}}, run.ContextUsage{})

	activeSync := decodeTranscriptSync(t, performTranscriptSync(t, router, "alice", created.ID, &sessionpb.TranscriptSyncRequest{
		KnownTurns: knownTurnVersions(initial.Turns...),
	}, 200))
	if activeSync.GetStopCode() != sessionpb.TranscriptStopCode_TRANSCRIPT_STOP_NONE ||
		activeSync.GetRunningRevision() == "" || len(activeSync.TurnIds) != 2 || len(activeSync.ChangedTurns) != 1 ||
		activeSync.ChangedTurns[0].GetStatus() != string(run.Running) ||
		activeSync.ChangedTurns[0].GetParts()[0].GetText() != "Working" {
		t.Fatalf("unexpected active sync: %+v", activeSync)
	}
	runningTurn := activeSync.ChangedTurns[0]
	known := knownTurnVersions(initial.Turns[0], runningTurn)

	// Matching running_revision omits even the running turn body.
	unchangedResp := performTranscriptSync(t, router, "alice", created.ID, &sessionpb.TranscriptSyncRequest{
		KnownTurns:      known,
		RunningRevision: activeSync.GetRunningRevision(),
	}, 200)
	unchanged := decodeTranscriptSync(t, unchangedResp)
	if unchanged.GetStopCode() != sessionpb.TranscriptStopCode_TRANSCRIPT_STOP_NONE ||
		unchanged.GetRunningRevision() != activeSync.GetRunningRevision() || len(unchanged.ChangedTurns) != 0 {
		t.Fatalf("expected unchanged running sync to omit turns: %+v", unchanged)
	}

	// Updating parts advances running_revision and triggers delivery on the next sync.
	input.OnProgress([]run.TurnPart{{Kind: "text", Text: strings.Repeat("Working closely ", 80)}}, run.ContextUsage{})
	updated := decodeTranscriptSync(t, performTranscriptSync(t, router, "alice", created.ID, &sessionpb.TranscriptSyncRequest{
		KnownTurns:      known,
		RunningRevision: activeSync.GetRunningRevision(),
	}, 200))
	if updated.GetStopCode() != sessionpb.TranscriptStopCode_TRANSCRIPT_STOP_NONE ||
		updated.GetRunningRevision() == activeSync.GetRunningRevision() || len(updated.ChangedTurns) != 1 ||
		!strings.HasPrefix(updated.ChangedTurns[0].GetParts()[0].GetText(), "Working closely") {
		t.Fatalf("expected updated running turn: %+v", updated)
	}

	// Verify Zstd compression and prefix-truncation safety on the sync response.
	rawResp := performTranscriptSync(t, router, "alice", created.ID, &sessionpb.TranscriptSyncRequest{
		KnownTurns: known,
	}, 200)
	zstdResp := performTranscriptSync(t, router, "alice", created.ID, &sessionpb.TranscriptSyncRequest{
		KnownTurns: known,
	}, 200, "Accept-Encoding", "zstd")
	if zstdResp.Header().Get("Content-Encoding") != "zstd" {
		t.Fatalf("expected zstd response encoding, got %q", zstdResp.Header().Get("Content-Encoding"))
	}
	zstdReader, err := zstd.NewReader(nil, zstd.WithDecoderMaxWindow(8<<20))
	if err != nil {
		t.Fatal(err)
	}
	decodedZstd, err := zstdReader.DecodeAll(zstdResp.Body.Bytes(), nil)
	zstdReader.Close()
	if err != nil || !bytes.Equal(decodedZstd, rawResp.Body.Bytes()) {
		t.Fatalf("zstd sync payload mismatch: %v", err)
	}
	checkTranscriptCompletion(t, rawResp.Body.Bytes(), &sessionpb.TranscriptSyncResponse{Complete: true},
		&sessionpb.TranscriptSyncResponse{})

	// Complete the second turn and verify STOP_IDLE + empty running_revision.
	agent.finish <- run.Result{Output: "Second done."}
	var doneSync *sessionpb.TranscriptSyncResponse
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		doneSync = decodeTranscriptSync(t, performTranscriptSync(t, router, "alice", created.ID, &sessionpb.TranscriptSyncRequest{
			KnownTurns:      known,
			RunningRevision: updated.GetRunningRevision(),
		}, 200))
		if doneSync.GetStopCode() == sessionpb.TranscriptStopCode_TRANSCRIPT_STOP_IDLE {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if doneSync.GetStopCode() != sessionpb.TranscriptStopCode_TRANSCRIPT_STOP_IDLE ||
		doneSync.GetRunningRevision() != "" || len(doneSync.ChangedTurns) != 1 ||
		doneSync.ChangedTurns[0].GetStatus() != string(run.Succeeded) {
		t.Fatalf("expected completed turn with STOP_IDLE: %+v", doneSync)
	}

	// Verify foreign/missing session returns TRANSCRIPT_STOP_NOT_FOUND.
	foreign := decodeTranscriptSync(t, performTranscriptSync(t, router, "bob", created.ID, &sessionpb.TranscriptSyncRequest{}, 200))
	if foreign.Session != nil || foreign.GetStopCode() != sessionpb.TranscriptStopCode_TRANSCRIPT_STOP_NOT_FOUND {
		t.Fatalf("foreign sync = %+v, want STOP_NOT_FOUND", foreign)
	}

	// Verify displaced earlierTurn tracking.
	now := time.Now().UTC()
	const displacedID = "displaced-sync"
	if err := repo.Conversations.CreateSession(t.Context(), run.Session{
		ID: displacedID, OwnerID: "alice", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	var earlierID string
	for i := range run.TranscriptPageSize + 1 {
		id := fmt.Sprintf("disp-%d", i+1)
		if _, err := repo.Conversations.Enqueue(t.Context(), run.Run{
			ID: id, OwnerID: "alice", SessionID: displacedID, Status: run.Queued, CreatedAt: now, UpdatedAt: now,
		}, "Displaced", i != 0); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			earlierID = id
			if _, err := repo.Conversations.ClaimStep(t.Context(), "", "test-worker", now, time.Hour); err != nil {
				t.Fatal(err)
			}
		} else if err := repo.Conversations.RequestStop(t.Context(), "alice", displacedID, id, now); err != nil {
			t.Fatal(err)
		}
	}
	displacedPage := decodeTranscript(t, perform(t, router, "alice", "GET", "/sessions/"+displacedID+"/transcript", nil, 200))
	displacedSync := decodeTranscriptSync(t, performTranscriptSync(t, router, "alice", displacedID, &sessionpb.TranscriptSyncRequest{
		KnownTurns:         knownTurnVersions(displacedPage.Turns...),
		IncludeEarlierTurn: true,
	}, 200))
	if displacedSync.GetEarlierTurnId() != earlierID || len(displacedSync.ChangedTurns) != 1 ||
		displacedSync.ChangedTurns[0].GetId() != earlierID {
		t.Fatalf("unexpected displaced earlier turn sync: %+v", displacedSync)
	}

	// Verify validation and cross-origin protections.
	badCT := httptest.NewRequestWithContext(
		auth.WithUser(t.Context(), auth.User{ID: "alice"}),
		http.MethodPost, Prefix+path+"/transcript", bytes.NewReader([]byte("{}")),
	)
	badCT.Header.Set("Content-Type", "application/json")
	checkCode(t, serve(t, router, badCT, 415), "PROTOBUF_REQUIRED")

	badBody := httptest.NewRequestWithContext(
		auth.WithUser(t.Context(), auth.User{ID: "alice"}),
		http.MethodPost, Prefix+path+"/transcript", bytes.NewReader([]byte{0xff, 0xff, 0xff}),
	)
	badBody.Header.Set("Content-Type", httpserver.ProtobufMediaType)
	checkCode(t, serve(t, router, badBody, 400), "INVALID_TRANSCRIPT_SYNC")

	tooMany := &sessionpb.TranscriptSyncRequest{KnownTurns: make([]*sessionpb.TurnVersion, run.MaxKnownTranscriptTurns+1)}
	checkCode(t, performTranscriptSync(t, router, "alice", created.ID, tooMany, 400), "INVALID_TRANSCRIPT_SYNC")

	oversized := httptest.NewRequestWithContext(
		auth.WithUser(t.Context(), auth.User{ID: "alice"}),
		http.MethodPost, Prefix+path+"/transcript", bytes.NewReader(bytes.Repeat([]byte("a"), maxTranscriptSyncRequestBytes+1)),
	)
	oversized.Header.Set("Content-Type", httpserver.ProtobufMediaType)
	checkCode(t, serve(t, router, oversized, 413), "REQUEST_TOO_LARGE")

	crossOrigin := httptest.NewRequestWithContext(
		auth.WithUser(t.Context(), auth.User{ID: "alice"}),
		http.MethodPost, Prefix+path+"/transcript", bytes.NewReader(nil),
	)
	crossOrigin.Header.Set("Content-Type", httpserver.ProtobufMediaType)
	crossOrigin.Header.Set("Origin", "https://evil.example.test")
	crossOrigin.Header.Set("Sec-Fetch-Site", "cross-site")
	checkCode(t, serve(t, router, crossOrigin, 403), "CROSS_ORIGIN_REQUEST")
}

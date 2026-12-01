package sessiontransfer_test

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/adapter/sessiontransfer"
	"github.com/OXeu/shinona/internal/adapter/sqlstore"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/run"
)

func TestAttachmentServesOnlyTheOwnersVisibleTurn(t *testing.T) {
	ctx := t.Context()
	repo, err := sqlstore.Open(ctx, dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	if _, err := repo.Accounts.OAuthUser(ctx, auth.Identity{Issuer: "https://fixture.example.test", Subject: "owner", Email: "owner@example.test"}, "owner"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := repo.Conversations.CreateSession(ctx, run.Session{ID: "session", OwnerID: "owner", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	var pngFile bytes.Buffer
	if err := png.Encode(&pngFile, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	attachment := run.Image{Name: "fixture.png", MediaType: "image/png", Data: base64.StdEncoding.EncodeToString(pngFile.Bytes())}
	mismatched := attachment
	mismatched.MediaType = "image/jpeg"
	_, err = repo.Conversations.Enqueue(ctx, run.Run{
		ID: "turn", OwnerID: "owner", SessionID: "session", Status: run.Queued, CreatedAt: now, UpdatedAt: now,
		Payload: run.Payload{Images: []run.Image{attachment, mismatched}},
	}, "Fixture", false)
	if err != nil {
		t.Fatal(err)
	}
	if claimed, err := repo.Conversations.ClaimStep(ctx, "", "test-worker", now, time.Hour); err != nil || claimed == nil || claimed.ID != "turn" {
		t.Fatalf("claim fixture turn: %v, %v", claimed, err)
	}
	if err := repo.Conversations.CompleteStep(ctx, "turn", "test-worker", run.Completion{Status: run.Succeeded, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	service := run.NewService(repo.RunStores(), nil, nil, &run.Controls{}, nil, run.DefaultWorkspaceTimeouts())
	mux := http.NewServeMux()
	mux.Handle("GET "+sessiontransfer.AttachmentPath, sessiontransfer.Attachment(service, slog.New(slog.DiscardHandler)))
	requestImage := func(owner, session, index, tag string) *httptest.ResponseRecorder {
		request := httptest.NewRequestWithContext(auth.WithUser(ctx, auth.User{ID: owner}), http.MethodGet,
			"/api/v1/sessions/"+session+"/turns/turn/attachments/"+index, nil)
		if tag != "" {
			request.Header.Set("If-None-Match", tag)
		}
		result := httptest.NewRecorder()
		mux.ServeHTTP(result, request)
		return result
	}
	result := requestImage("owner", "session", "0", "")
	if result.Code != http.StatusOK || result.Header().Get("Content-Type") != "image/png" ||
		result.Header().Get("Cache-Control") != "private, no-cache" || !bytes.Equal(result.Body.Bytes(), pngFile.Bytes()) {
		t.Fatalf("attachment response: %d %v", result.Code, result.Header())
	}
	tag := result.Header().Get("ETag")
	if conditional := requestImage("owner", "session", "0", tag); tag == "" ||
		conditional.Code != http.StatusNotModified || conditional.Body.Len() != 0 {
		t.Fatalf("conditional attachment: %d %s", conditional.Code, conditional.Body)
	}
	if result := requestImage("owner", "session", "1", ""); result.Code != http.StatusNotFound || result.Header().Get("ETag") != "" {
		t.Fatalf("mislabeled stored attachment: %d %v", result.Code, result.Header())
	}
	for _, request := range []struct{ owner, session, index string }{
		{"other", "session", "0"}, {"", "session", "0"}, {"owner", "missing", "0"},
		{"owner", "session", "2"}, {"owner", "session", "-1"},
	} {
		if result := requestImage(request.owner, request.session, request.index, tag); result.Code != http.StatusNotFound {
			t.Fatalf("forbidden attachment request %v returned %d", request, result.Code)
		}
	}
	if _, err := repo.Conversations.RevertTurn(ctx, "owner", "session", "turn", "turn", now); err != nil {
		t.Fatal(err)
	}
	if result := requestImage("owner", "session", "0", tag); result.Code != http.StatusNotFound {
		t.Fatalf("reverted image returned %d", result.Code)
	}
}

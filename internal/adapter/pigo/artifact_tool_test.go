package pigo

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/sky-valley/pi/ai"

	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
)

func TestPublishArtifactHybridStorage(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int
	}{
		{"empty", 0}, {"exact limit", run.MaxPersistedArtifactBytes}, {"live", run.MaxPersistedArtifactBytes + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := bytes.Repeat([]byte{0xff, 0, '\n', 0x80}, (tc.size+3)/4)[:tc.size]
			ws := &artifactWorkspaceFixture{data: data}
			store := &artifactStoreFixture{}
			input := run.Input{OwnerID: "owner", SessionID: "session", RunID: "turn"}
			tool := publishArtifactTool(store, input, ws)
			args := map[string]any{"path": "out/report.bin", "summary": "Binary report"}
			result, err := tool.Execute(t.Context(), "call", args, nil)
			if err != nil || result.IsError || store.creates != 1 {
				t.Fatalf("publish = %+v, %v, creates = %d", result, err, store.creates)
			}
			got := store.item
			persisted := tc.size <= run.MaxPersistedArtifactBytes
			if got.OwnerID != input.OwnerID || got.SessionID != input.SessionID || got.TurnID != input.RunID ||
				got.Path != "out/report.bin" || got.Name != "report.bin" || got.Summary != "Binary report" ||
				got.SizeBytes != int64(tc.size) || got.Persisted != persisted {
				t.Fatalf("stored artifact = %+v", got)
			}
			if persisted && !bytes.Equal(store.data, data) {
				t.Errorf("stored bytes differ from the original (%d bytes)", len(store.data))
			}
			if !persisted && (store.data != nil || ws.reads != 1) {
				t.Errorf("live artifact stored %d bytes after %d content reads", len(store.data), ws.reads)
			}
			ws.unavailable = true
			if result, err := tool.Execute(t.Context(), "call", args, nil); err != nil || result.IsError || store.creates != 1 {
				t.Fatalf("replayed publish = %+v, %v, creates = %d", result, err, store.creates)
			}
		})
	}
}

func TestPublishArtifactRejectsUnsafePaths(t *testing.T) {
	for _, file := range []string{"", ".", "/absolute", "../parent", "out/../file", ".git/config", "out/.git/config", "C:\\file"} {
		store := &artifactStoreFixture{}
		input := run.Input{OwnerID: "owner", SessionID: "session", RunID: "turn"}
		result, err := publishArtifactTool(store, input, nil).Execute(t.Context(), "call", map[string]any{"path": file}, nil)
		if err != nil || !result.IsError || store.creates != 0 {
			t.Errorf("path %q yielded %+v, %v", file, result, err)
		}
	}
}

func TestPublishArtifactStreamsAndPersistsTranscriptPart(t *testing.T) {
	fixture := scriptedAgent(t,
		ai.AssistantMessage{StopReason: ai.StopToolUse, Content: ai.ContentList{
			ai.ToolCall{ID: "report", Name: publishArtifact, Arguments: map[string]any{
				"path": "out/data.csv", "name": "Report.csv", "summary": "Daily report",
			}},
		}},
		ai.AssistantMessage{Content: ai.ContentList{ai.TextContent{Text: "Here is the report."}}},
	)
	store := &artifactStoreFixture{}
	isArtifact := func(part run.TurnPart) bool {
		var metadata run.Artifact
		return part.Kind == "artifact" && part.Tool == publishArtifact && part.Status == "completed" &&
			json.Unmarshal([]byte(part.Output), &metadata) == nil && metadata == store.item
	}
	var streamed bool
	result, err := runSteps(t.Context(), fixture, run.Input{
		RunID: "turn", OwnerID: "owner", SessionID: "session", Prompt: "Publish the report.", Artifacts: store,
		Payload: run.Payload{Options: run.Options{Permission: run.ReadOnly}},
		OnProgress: func(parts []run.TurnPart, _ run.ContextUsage) {
			streamed = streamed || slices.ContainsFunc(parts, isArtifact)
		},
	}, &artifactWorkspaceFixture{data: []byte("date,total\n2026-12-02,42\n")})
	if err != nil || !streamed || !slices.ContainsFunc(result.Parts, isArtifact) {
		t.Fatalf("streamed = %t, parts = %+v, error = %v", streamed, result.Parts, err)
	}
	if store.item.Name != "Report.csv" || !strings.HasPrefix(store.item.MediaType, "text/csv") {
		t.Errorf("stored artifact = %+v", store.item)
	}
}

type artifactStoreFixture struct {
	run.ArtifactStore
	item    run.Artifact
	data    []byte
	creates int
}

func (s *artifactStoreFixture) CreateArtifact(_ context.Context, item run.Artifact, data []byte) (run.Artifact, error) {
	s.item, s.data = item, data
	s.creates++
	return item, nil
}

func (s *artifactStoreFixture) GetArtifact(_ context.Context, ownerID, id string) (run.Artifact, []byte, error) {
	if s.item.ID == id && s.item.OwnerID == ownerID {
		return s.item, s.data, nil
	}
	return run.Artifact{}, nil, run.ErrArtifactNotFound
}

type artifactWorkspaceFixture struct {
	sandbox.Workspace
	data        []byte
	unavailable bool
	reads       int
}

func (ws *artifactWorkspaceFixture) Exec(_ context.Context, command sandbox.Command) (sandbox.Result, error) {
	if ws.unavailable {
		return sandbox.Result{ExitCode: 42}, nil
	}
	fingerprint := fmt.Sprintf("%d:fixture", len(ws.data))
	if command.Args[4] == "" {
		return sandbox.Result{Stdout: fingerprint}, nil
	}
	block, err := strconv.Atoi(command.Args[6])
	if err != nil {
		return sandbox.Result{}, err
	}
	start := block * sandbox.MaxFileBytes
	ws.reads++
	return sandbox.Result{Stdout: string(ws.data[start:min(start+command.OutputLimit(), len(ws.data))])}, nil
}

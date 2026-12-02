package pigo

import (
	"cmp"
	"context"
	"crypto/sha256"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"

	"github.com/sky-valley/pi/agent"
	"github.com/sky-valley/pi/ai"

	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
)

const publishArtifact = "publish_artifact"

type publishedArtifact struct {
	metadata string
	label    string
}

func publishArtifactTool(store run.ArtifactStore, input run.Input, ws sandbox.Workspace) agent.AgentTool {
	return agent.AgentTool{
		Name: publishArtifact, Label: publishArtifact,
		Description: "Publish a workspace file as a downloadable artifact in this conversation. " +
			"Files up to 4 MiB are saved with the conversation. Larger files remain in the workspace.",
		Parameters: toolParameters(ai.Prop("path", ai.String()), ai.Opt("name", ai.String()), ai.Opt("summary", ai.String())),
		Execute: func(ctx context.Context, callID string, args map[string]any, _ agent.ToolUpdateFunc) (agent.AgentToolResult, error) {
			artifact, err := saveArtifact(ctx, store, input, ws, callID, args)
			if err != nil {
				if errors.Is(err, run.ErrArtifactInvalid) || errors.Is(err, run.ErrArtifactExpired) {
					return toolFailure(err.Error()), nil
				}
				return agent.AgentToolResult{}, err
			}
			metadata, err := json.Marshal(artifact)
			if err != nil {
				return agent.AgentToolResult{}, err
			}
			result := textResult(fmt.Sprintf("Published %q as an artifact.", artifact.Name))
			result.Details = publishedArtifact{metadata: string(metadata), label: cmp.Or(artifact.Summary, artifact.Name)}
			return result, nil
		},
	}
}

func saveArtifact(ctx context.Context, store run.ArtifactStore, input run.Input, ws sandbox.Workspace,
	callID string, args map[string]any,
) (run.Artifact, error) {
	name, _ := args["name"].(string)
	summary, _ := args["summary"].(string)
	filePath, _ := args["path"].(string)
	// A yielded step may replay a tool call whose artifact write already committed.
	id := fmt.Sprintf("%x", sha256.Sum256([]byte(input.RunID+"\x00"+callID)))
	item := run.Artifact{
		ID: id, OwnerID: input.OwnerID, SessionID: input.SessionID, TurnID: input.RunID,
		Path: filePath, Name: cmp.Or(strings.TrimSpace(name), path.Base(filePath)), Summary: strings.TrimSpace(summary),
	}
	if err := item.Validate(nil); err != nil {
		return run.Artifact{}, err
	}
	recorded, err := recordedArtifact(ctx, store, item)
	if !errors.Is(err, run.ErrArtifactNotFound) {
		return recorded, err
	}
	data, err := captureArtifact(ctx, ws, &item)
	if err != nil {
		return run.Artifact{}, err
	}
	recorded, err = store.CreateArtifact(ctx, item, data)
	if errors.Is(err, run.ErrArtifactInvalid) {
		if existing, lookupErr := recordedArtifact(ctx, store, item); !errors.Is(lookupErr, run.ErrArtifactNotFound) {
			return existing, lookupErr
		}
	}
	return recorded, err
}

func recordedArtifact(ctx context.Context, store run.ArtifactStore, item run.Artifact) (run.Artifact, error) {
	recorded, _, err := store.GetArtifact(ctx, item.OwnerID, item.ID)
	if err == nil && (recorded.SessionID != item.SessionID || recorded.TurnID != item.TurnID ||
		recorded.Path != item.Path || recorded.Name != item.Name || recorded.Summary != item.Summary) {
		return run.Artifact{}, run.ErrArtifactInvalid
	}
	return recorded, err
}

func captureArtifact(ctx context.Context, ws sandbox.Workspace, item *run.Artifact) ([]byte, error) {
	file, size, err := run.OpenWorkspaceArtifact(ctx, ws, item.Path)
	if err != nil {
		return nil, err
	}
	item.SizeBytes, item.Persisted = size, size <= run.MaxPersistedArtifactBytes
	readSize := min(size, 512)
	if item.Persisted {
		readSize = size
	}
	data := make([]byte, readSize)
	if _, err := io.ReadFull(file, data); err != nil {
		return nil, err
	}
	item.MediaType = artifactMediaType(item.Path, data)
	if !item.Persisted {
		return nil, nil
	}
	return data, nil
}

func artifactMediaType(filePath string, sample []byte) string {
	sniffed := http.DetectContentType(sample)
	extension := mime.TypeByExtension(path.Ext(filePath))
	if sniffed == "application/octet-stream" || strings.HasPrefix(sniffed, "text/plain") {
		return cmp.Or(extension, sniffed)
	}
	return sniffed
}

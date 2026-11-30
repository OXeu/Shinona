package rest

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/run"
)

const transcriptSyncTagHeader = "X-Shinona-Sync-Tag"

func transcriptSyncTag(state run.TranscriptState, settings run.Settings, revision string, includeEarlierTurn bool) (string, error) {
	if state.Sync == nil {
		return "", nil
	}
	state.Session.CreatedAt = state.Session.CreatedAt.UTC()
	state.Session.UpdatedAt = state.Session.UpdatedAt.UTC()
	encoded, err := json.Marshal(struct {
		State              run.TranscriptState
		Settings           run.Settings
		RunningRevision    string
		IncludeEarlierTurn bool
	}{state, settings, revision, includeEarlierTurn})
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(encoded)
	return base64.RawURLEncoding.EncodeToString(hash[:16]), nil
}

func (r *handler) checkTranscriptSyncTag(c *gin.Context, owner, id string, includeEarlierTurn bool) (bool, error) {
	clientTag := c.GetHeader(transcriptSyncTagHeader)
	if clientTag == "" {
		return false, nil
	}
	ctx := c.Request.Context()
	state, revision, err := r.service.CheckTranscriptSync(ctx, owner, id)
	if err == nil {
		c.Request = c.Request.WithContext(run.WithTranscriptState(ctx, owner, id, state))
	}
	if err != nil || state == nil || state.Sync == nil {
		return false, err
	}
	settings, err := r.service.TranscriptSettings(ctx, owner, state.Sync)
	if err != nil {
		return false, err
	}
	tag, err := transcriptSyncTag(*state, settings, revision, includeEarlierTurn)
	if err != nil || tag != clientTag {
		return false, err
	}
	c.Header("Cache-Control", "private, no-store")
	c.Status(http.StatusNoContent)
	return true, nil
}

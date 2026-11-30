package rest

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"google.golang.org/protobuf/proto"

	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/adapter/sessiontransfer"
	"github.com/OXeu/shinona/internal/adapter/sessiontransfer/sessionpb"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/timing"
)

const (
	maxTranscriptSyncRequestBytes = 64 << 10
	syncChangedTurnField          = 4
	syncCompleteField             = 8
)

func (r *handler) syncTranscript(c *gin.Context) {
	var path resourceID
	if !bind(c, &path, false) {
		return
	}
	if path.ID == "" {
		reject(c, http.StatusBadRequest, "INVALID_RESOURCE_PATH", "Invalid resource path.")
		return
	}
	contentType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || contentType != httpserver.ProtobufMediaType {
		reject(c, http.StatusUnsupportedMediaType, "PROTOBUF_REQUIRED", "An application/protobuf body is required.")
		return
	}
	req, ok := readTranscriptSyncRequest(c)
	if !ok {
		return
	}
	known := make(map[string]run.TurnVersion, len(req.KnownTurns))
	for _, version := range req.KnownTurns {
		if version.Id == "" {
			continue
		}
		updated, err := time.Parse(time.RFC3339Nano, version.GetUpdatedAt())
		if err == nil {
			known[version.Id] = run.TurnVersion{ID: version.Id, UpdatedAt: updated, Status: run.Status(version.Status)}
		}
	}
	ctx := c.Request.Context()
	owner := auth.CurrentUser(ctx).ID
	c.Header("X-Content-Type-Options", "nosniff")
	wait := timing.Start(ctx, "transcript_wait")
	if err := r.pagedTranscript.Acquire(ctx, 1); err != nil {
		wait()
		r.writeTranscriptFailure(c, err)
		return
	}
	wait()
	defer r.pagedTranscript.Release(1)

	query := run.TranscriptSyncQuery{
		Known:              known,
		IncludeEarlierTurn: req.GetIncludeEarlierTurn(),
		RunningRevision:    req.GetRunningRevision(),
	}
	if err := r.syncTranscriptResponse(c, owner, path.ID, query); err != nil {
		r.writeTranscriptFailure(c, err)
	}
}

func readTranscriptSyncRequest(c *gin.Context) (*sessionpb.TranscriptSyncRequest, bool) {
	writer := unwrapResponseWriter(c.Writer)
	payload, err := io.ReadAll(http.MaxBytesReader(writer, c.Request.Body, maxTranscriptSyncRequestBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			reject(c, http.StatusRequestEntityTooLarge, "REQUEST_TOO_LARGE", "Request body is too large.")
		} else {
			reject(c, http.StatusBadRequest, "INVALID_TRANSCRIPT_SYNC", "Invalid transcript sync request.")
		}
		return nil, false
	}
	var req sessionpb.TranscriptSyncRequest
	if err := proto.Unmarshal(payload, &req); err != nil || len(req.KnownTurns) > run.MaxKnownTranscriptTurns {
		reject(c, http.StatusBadRequest, "INVALID_TRANSCRIPT_SYNC", "Invalid transcript sync request.")
		return nil, false
	}
	return &req, true
}

func unwrapResponseWriter(w http.ResponseWriter) http.ResponseWriter {
	for {
		wrapper, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return w
		}
		w = wrapper.Unwrap()
	}
}

func (r *handler) syncTranscriptResponse(c *gin.Context, owner, sessionID string,
	query run.TranscriptSyncQuery,
) error {
	unchanged, err := r.checkTranscriptSyncTag(c, owner, sessionID, query.IncludeEarlierTurn)
	if err != nil || unchanged {
		return err
	}
	ctx := c.Request.Context()
	load := timing.Start(ctx, "transcript_load")
	update, err := r.service.TranscriptUpdate(ctx, owner, sessionID, query)
	load()
	if err != nil {
		return err
	}
	var syncState *run.TranscriptSyncState
	if update != nil {
		syncState = update.Sync
	}
	loadSettings := timing.Start(ctx, "sandbox_settings")
	settings, err := r.service.TranscriptSettings(ctx, owner, syncState)
	loadSettings()
	if err != nil {
		return err
	}
	meta := &sessionpb.TranscriptSyncResponse{
		SandboxSettings: sessiontransfer.SandboxSettings(settings),
		StopCode:        transcriptStopCode(nil),
	}
	var turns [][]byte
	if update != nil {
		meta.Session = sessiontransfer.Summary(update.Session)
		meta.LastOptions = sessiontransfer.RunOptions(update.LastOptions)
		meta.NextBeforeSequence = int32(update.NextBeforeSequence)
		meta.StopCode = transcriptStopCode(&update.Session)
		meta.RunningRevision = update.RunningRevision
		meta.TurnIds = make([]string, len(update.Versions))
		for i, version := range update.Versions {
			meta.TurnIds[i] = version.ID
		}
		if update.EarlierTurn != nil {
			meta.EarlierTurnId = update.EarlierTurn.ID
		}
		turns, err = r.encodeTranscriptTurns(ctx, update.ChangedTurns)
		if err != nil {
			return err
		}
		tag, err := transcriptSyncTag(update.TranscriptState, settings, update.RunningRevision, query.IncludeEarlierTurn)
		if err != nil {
			return err
		}
		c.Header(transcriptSyncTagHeader, tag)
	}
	zstd := httpserver.NegotiateZstd(c.Writer, c.Request)
	_, err = writeEncodedTranscriptProtobuf(c, meta, turns, syncChangedTurnField, syncCompleteField, zstd, nil)
	return err
}

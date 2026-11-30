package rest

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/adapter/sessiontransfer"
	"github.com/OXeu/shinona/internal/adapter/sessiontransfer/sessionpb"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/timing"
)

const (
	maxCachedTranscriptResponse = 512 << 10
	maxFullTranscriptBytes      = 128 << 20
	fullTranscriptTimeout       = 45 * time.Second
	transcriptErrorWriteTime    = 2 * time.Second
)

// Fields of sessionpb.TranscriptPage written around the cached Turn messages.
const (
	pageTurnField     = 5
	pageCompleteField = 6
)

type transcriptPageKey struct {
	owner, session, policies                 string
	selected                                 sandbox.Policy
	before                                   int
	head, project, title, syncTag            string
	updatedAt                                int64
	updatedNanos, zoneOffset                 int
	turnCount                                int
	defaultTitle, pinned, unread, zstd, full bool
}

type transcriptPageBody struct {
	contentType string
	encoding    string
	syncTag     string
	data        []byte
}

func (key transcriptPageKey) latest() bool {
	return !key.full && key.before == 0
}

func (key transcriptPageKey) withSettings(settings run.Settings) transcriptPageKey {
	key.selected = settings.Selected
	var policies strings.Builder
	for _, policy := range settings.Available {
		policies.WriteString(string(policy))
		policies.WriteByte(',')
	}
	key.policies = policies.String()
	return key
}

func (key transcriptPageKey) withState(state run.TranscriptState) transcriptPageKey {
	session := state.Session
	key.head, key.project, key.title = state.HeadID, session.ProjectID, session.Title
	key.updatedAt, key.updatedNanos = session.UpdatedAt.Unix(), session.UpdatedAt.Nanosecond()
	_, key.zoneOffset = session.UpdatedAt.Zone()
	key.turnCount, key.pinned, key.unread = session.TurnCount, session.Pinned, session.Unread
	key.defaultTitle = session.TurnCount == 0 && !session.CustomTitle
	return key
}

func (r *handler) lookupTranscriptKey(ctx context.Context, key transcriptPageKey) (transcriptPageKey, bool, context.Context, error) {
	if r.transcriptPages == nil {
		return key, false, ctx, nil
	}
	readState := r.service.TranscriptState
	if key.latest() {
		readState = r.service.TranscriptSyncState
	}
	state, err := readState(ctx, key.owner, key.session)
	if err == nil && key.latest() {
		ctx = run.WithTranscriptState(ctx, key.owner, key.session, state)
	}
	if err != nil || state == nil || state.Session.Active {
		return key, false, ctx, err
	}
	if key.latest() {
		settings, err := r.service.TranscriptSettings(ctx, key.owner, state.Sync)
		if err != nil {
			return key, false, ctx, err
		}
		key = key.withSettings(settings)
		key.syncTag, err = transcriptSyncTag(*state, settings, "", true)
		if err != nil {
			return key, false, ctx, err
		}
	}
	return key.withState(*state), true, ctx, nil
}

func (r *handler) serveCachedTranscript(c *gin.Context, key transcriptPageKey) bool {
	lookup := timing.Start(c.Request.Context(), "transcript_response_cache_hit")
	hit, ok := r.transcriptPages.Get(key)
	if !ok {
		return false
	}
	lookup()
	c.Header(transcriptSyncTagHeader, hit.syncTag)
	c.Header("Content-Encoding", hit.encoding)
	c.Header("Cache-Control", "private, no-store")
	c.Data(http.StatusOK, hit.contentType, hit.data)
	return true
}

func (r *handler) saveTranscriptResponse(c *gin.Context, key transcriptPageKey, state run.TranscriptState, capture *boundedCapture) {
	if capture == nil || capture.overflow {
		return
	}
	// Use the state captured with these turns, even if a concurrent write
	// changed the session after the initial cache lookup.
	key = key.withState(state)
	encoding := c.Writer.Header().Get("Content-Encoding")
	body := transcriptPageBody{
		contentType: c.Writer.Header().Get("Content-Type"), encoding: encoding, syncTag: key.syncTag, data: capture.Bytes(),
	}
	size := capture.Cap() + len(key.owner) + len(key.session) + len(key.policies) + len(key.head) +
		len(key.project) + len(key.title) + len(key.selected) + len(key.syncTag)
	r.transcriptPages.Put(key, body, size)
}

func transcriptStopCode(session *run.Session) sessionpb.TranscriptStopCode {
	if session == nil {
		return sessionpb.TranscriptStopCode_TRANSCRIPT_STOP_NOT_FOUND
	}
	if !session.Active {
		return sessionpb.TranscriptStopCode_TRANSCRIPT_STOP_IDLE
	}
	return sessionpb.TranscriptStopCode_TRANSCRIPT_STOP_NONE
}

func (r *handler) encodeTranscriptTurns(ctx context.Context, items []run.Run) ([][]byte, error) {
	turns := make([][]byte, len(items))
	for i, turn := range items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		body, err := r.transcriptTurns.encode(ctx, turn)
		if err != nil {
			return nil, err
		}
		turns[i] = body
	}
	return turns, nil
}

func (r *handler) pagedTranscriptResponse(c *gin.Context, key transcriptPageKey, settings run.Settings) error {
	ctx := c.Request.Context()
	load := timing.Start(ctx, "transcript_load")
	page, err := r.service.TranscriptPage(ctx, key.owner, key.session, key.before)
	load()
	if err != nil {
		return err
	}
	if key.latest() {
		var state *run.TranscriptSyncState
		if page != nil {
			state = page.Sync
		}
		settings, err = r.service.TranscriptSettings(ctx, key.owner, state)
		if err != nil {
			return err
		}
		key = key.withSettings(settings)
	}
	meta := &sessionpb.TranscriptPage{
		SandboxSettings: sessiontransfer.SandboxSettings(settings),
		StopCode:        transcriptStopCode(nil),
	}
	var turns [][]byte
	if page != nil {
		meta.Session = sessiontransfer.Summary(page.Session)
		meta.LastOptions = sessiontransfer.RunOptions(page.LastOptions())
		meta.NextBeforeSequence = int32(page.NextBeforeSequence)
		meta.StopCode = transcriptStopCode(&page.Session)
		meta.RunningRevision = page.RunningRevision
		if page.EarlierTurn != nil {
			meta.EarlierTurn = sessiontransfer.Turn(*page.EarlierTurn)
		}
		turns, err = r.encodeTranscriptTurns(ctx, page.Turns)
		if err != nil {
			return err
		}
	}
	if key.latest() && page != nil {
		key.syncTag, err = transcriptSyncTag(page.TranscriptState, settings, page.RunningRevision, true)
		if err != nil {
			return err
		}
		c.Header(transcriptSyncTagHeader, key.syncTag)
	}
	capture, err := writeEncodedTranscriptProtobuf(c, meta, turns, pageTurnField, pageCompleteField, key.zstd,
		func(size int, compress bool) bool {
			return r.transcriptPages != nil && page != nil && !page.Session.Active &&
				(compress || size <= maxCachedTranscriptResponse)
		})
	if err == nil && capture != nil {
		r.saveTranscriptResponse(c, key, page.TranscriptState, capture)
	}
	return err
}

func writeEncodedTranscriptProtobuf(c *gin.Context, meta proto.Message, turns [][]byte,
	turnField, completeField protowire.Number, zstd bool, shouldCapture func(size int, compress bool) bool,
) (*boundedCapture, error) {
	header, err := proto.Marshal(meta)
	if err != nil {
		return nil, err
	}
	var completion [16]byte
	end := protowire.AppendVarint(protowire.AppendTag(completion[:0], completeField, protowire.VarintType), 1)
	size := len(header) + len(end)
	for _, turn := range turns {
		size += protowire.SizeTag(turnField) + protowire.SizeBytes(len(turn))
	}
	compress := zstd && size >= httpserver.MinimumCompressSize
	var capture *boundedCapture
	if shouldCapture != nil && shouldCapture(size, compress) {
		capture = &boundedCapture{}
	}
	if !compress {
		c.Header("Content-Length", strconv.Itoa(size))
	}
	err = writeTranscriptResponse(c, httpserver.ProtobufMediaType, compress, capture, func(w *bufio.Writer) error {
		if _, err := w.Write(header); err != nil {
			return err
		}
		var prefix [16]byte
		for _, turn := range turns {
			tag := protowire.AppendTag(prefix[:0], turnField, protowire.BytesType)
			if _, err := w.Write(protowire.AppendVarint(tag, uint64(len(turn)))); err != nil {
				return err
			}
			if _, err := w.Write(turn); err != nil {
				return err
			}
		}
		// A valid Protobuf field prefix may omit turns. Mark completion
		// only after the last turn has been written.
		_, err := w.Write(end)
		return err
	})
	return capture, err
}

type boundedCapture struct {
	chunks   [][]byte
	length   int
	overflow bool
}

func (b *boundedCapture) Bytes() []byte {
	if len(b.chunks) == 1 {
		return b.chunks[0]
	}
	body := make([]byte, 0, b.length)
	for _, chunk := range b.chunks {
		body = append(body, chunk...)
	}
	return body
}

func (b *boundedCapture) Len() int { return b.length }

// Each chunk is allocated to the exact size written.
func (b *boundedCapture) Cap() int { return b.length }

func (b *boundedCapture) Write(data []byte) (int, error) {
	if b.overflow || len(data) == 0 {
		return len(data), nil
	}
	if len(data) > maxCachedTranscriptResponse-b.Len() {
		b.overflow = true
		b.chunks = nil
		b.length = 0
		return len(data), nil
	}
	// Large exports can overrun the cache limit. Avoid reallocating and
	// copying their prefix as it grows, and join only a cacheable response.
	chunk := make([]byte, len(data))
	copy(chunk, data)
	b.chunks = append(b.chunks, chunk)
	b.length += len(data)
	return len(data), nil
}

type transcriptWire struct {
	c      *gin.Context
	sink   io.Writer
	writer io.Writer
	finish func(bool) error
	zstd   bool
}

func (w *transcriptWire) Write(data []byte) (int, error) {
	if w.writer == nil {
		w.writer = w.sink
		if w.zstd && len(data) >= httpserver.MinimumCompressSize {
			w.writer, w.finish = httpserver.NewZstdResponse(w.c.Writer, w.sink)
		}
	}
	return w.writer.Write(data)
}

func writeTranscriptResponse(c *gin.Context, mediaType string, zstd bool, capture *boundedCapture, write func(*bufio.Writer) error) (err error) {
	c.Header("Content-Type", mediaType)
	c.Header("Cache-Control", "private, no-store")
	wire := transcriptWire{c: c, sink: c.Writer, zstd: zstd}
	if capture != nil {
		wire.sink = io.MultiWriter(c.Writer, capture)
	}
	defer func() {
		if wire.finish != nil {
			closeErr := wire.finish(err == nil)
			if err == nil {
				err = closeErr
			}
		}
	}()
	buffer := bufio.NewWriterSize(&wire, 32<<10)
	if err := write(buffer); err != nil {
		return err
	}
	return buffer.Flush()
}

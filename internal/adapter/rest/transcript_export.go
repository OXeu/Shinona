package rest

import (
	"context"
	"errors"
	"io"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/adapter/sessiontransfer"
	"github.com/OXeu/shinona/internal/adapter/sessiontransfer/sessionpb"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/timing"
)

func (r *handler) fullTranscriptResponse(c *gin.Context, key transcriptPageKey, settings run.Settings) error {
	ctx, finish := httpserver.StreamTiming(c.Writer, c.Request.Context())
	defer finish()
	defer timing.Start(ctx, "transcript_write")()

	var capture *boundedCapture
	var state run.TranscriptState
	err := r.service.StreamTranscript(ctx, key.owner, key.session, func(stream run.TranscriptStream) error {
		if r.transcriptPages != nil && stream.Session != nil && !stream.Session.Active {
			capture = &boundedCapture{}
			state = run.TranscriptState{Session: *stream.Session, HeadID: stream.HeadID}
		}
		return r.writeTranscriptExport(ctx, c, key.zstd, capture, stream, settings, maxFullTranscriptBytes)
	})
	if err == nil {
		r.saveTranscriptResponse(c, key, state, capture)
	}
	return err
}

func (r *handler) writeTranscriptExport(ctx context.Context, c *gin.Context, zstd bool, capture *boundedCapture,
	stream run.TranscriptStream, settings run.Settings, byteLimit int,
) error {
	var exportErr error
	writeFrames := func(buffer io.Writer) error {
		writer := sessiontransfer.NewTranscriptExportWriter(buffer, byteLimit)
		exportErr = r.writeExportFrames(ctx, writer, stream, settings)
		if exportErr != nil && !c.Writer.Written() {
			return exportErr
		}

		// Once a response starts, deliver errors in a terminal record. A socket
		// failure prevents writing that record and leaves the stream incomplete.
		return writer.WriteEnd(exportFailure(exportErr))
	}
	err := writeTranscriptResponse(c, sessiontransfer.TranscriptExportMediaType, zstd, capture, writeFrames)
	if err != nil {
		return err
	}
	return exportErr
}

func (r *handler) writeExportFrames(
	ctx context.Context, writer *sessiontransfer.TranscriptExportWriter, stream run.TranscriptStream, settings run.Settings,
) error {
	header := &sessionpb.TranscriptExportHeader{
		SandboxSettings: sessiontransfer.SandboxSettings(settings),
		LastOptions:     sessiontransfer.RunOptions(stream.LastOptions),
		TurnCount:       int32(stream.TurnCount),
	}
	if stream.Session != nil {
		header.Session = sessiontransfer.Summary(*stream.Session)
	}
	if err := writer.WriteHeader(header); err != nil {
		return err
	}
	for stream.Next != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		load := timing.Start(ctx, "transcript_load_batch")
		batch, err := stream.Next()
		load()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		if batch == nil {
			return ctx.Err()
		}
		if err := r.writeExportBatch(ctx, writer, batch); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (r *handler) writeExportBatch(ctx context.Context, writer *sessiontransfer.TranscriptExportWriter, batch []run.Run) error {
	for _, turn := range batch {
		if err := ctx.Err(); err != nil {
			return err
		}
		body, err := r.transcriptTurns.encode(ctx, turn)
		if err != nil {
			return err
		}
		if err := writer.WriteTurn(body); err != nil {
			return err
		}
	}
	return nil
}

func exportFailure(err error) sessionpb.TranscriptExportEnd_Failure {
	switch {
	case err == nil:
		return sessionpb.TranscriptExportEnd_NONE
	case errors.Is(err, run.ErrTranscriptExportLimit):
		return sessionpb.TranscriptExportEnd_LIMIT
	case errors.Is(err, context.DeadlineExceeded):
		return sessionpb.TranscriptExportEnd_TIMEOUT
	default:
		return sessionpb.TranscriptExportEnd_INTERNAL
	}
}

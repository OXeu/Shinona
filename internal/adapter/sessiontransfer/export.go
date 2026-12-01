package sessiontransfer

import (
	"encoding/binary"
	"io"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/OXeu/shinona/internal/adapter/sessiontransfer/sessionpb"
	"github.com/OXeu/shinona/internal/run"
)

// Reserve space for the length-prefixed terminal frame even at the byte limit.
const exportEndReserve = 16

// TranscriptExportWriter writes varint-delimited frames within an export byte limit.
type TranscriptExportWriter struct {
	writer    io.Writer
	remaining int
}

func NewTranscriptExportWriter(w io.Writer, byteLimit int) *TranscriptExportWriter {
	return &TranscriptExportWriter{writer: w, remaining: byteLimit - exportEndReserve}
}

func (w *TranscriptExportWriter) WriteHeader(header *sessionpb.TranscriptExportHeader) error {
	return w.writeFrame(&sessionpb.TranscriptExportFrame{Item: &sessionpb.TranscriptExportFrame_Header{Header: header}})
}

func (w *TranscriptExportWriter) WriteTurn(body []byte) error {
	// Reuse the encoded Turn without allocating a copy inside the envelope.
	frameSize := turnFieldSize(exportTurnField, len(body))
	var prefix [3 * binary.MaxVarintLen64]byte
	header := protowire.AppendVarint(prefix[:0], uint64(frameSize))
	return w.write(appendTurnFieldPrefix(header, exportTurnField, len(body)), body)
}

func (w *TranscriptExportWriter) WriteEnd(failure sessionpb.TranscriptExportEnd_Failure) error {
	w.remaining = exportEndReserve
	return w.writeFrame(&sessionpb.TranscriptExportFrame{Item: &sessionpb.TranscriptExportFrame_End{
		End: &sessionpb.TranscriptExportEnd{Failure: failure},
	}})
}

func (w *TranscriptExportWriter) writeFrame(frame *sessionpb.TranscriptExportFrame) error {
	body, err := proto.Marshal(frame)
	if err != nil {
		return err
	}
	var prefix [binary.MaxVarintLen64]byte
	return w.write(protowire.AppendVarint(prefix[:0], uint64(len(body))), body)
}

func (w *TranscriptExportWriter) write(prefix, payload []byte) error {
	size := len(prefix) + len(payload)
	if size > w.remaining {
		return run.ErrTranscriptExportLimit
	}
	if _, err := w.writer.Write(prefix); err != nil {
		return err
	}
	if _, err := w.writer.Write(payload); err != nil {
		return err
	}
	w.remaining -= size
	return nil
}

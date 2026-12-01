package sessiontransfer

import (
	"encoding/binary"
	"io"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/OXeu/shinona/internal/adapter/sessiontransfer/sessionpb"
)

// Field numbers from session_transfer.proto.
const (
	pageTurnField        = 5
	pageCompleteField    = 6
	syncChangedTurnField = 4
	syncCompleteField    = 8
	exportTurnField      = 2
)

// EncodedTranscript combines marshaled metadata with cached Turn messages.
type EncodedTranscript struct {
	header        []byte
	turns         [][]byte
	turnField     protowire.Number
	completeField protowire.Number
}

// EncodeTranscriptPage prepares a page whose metadata omits turns and completion.
func EncodeTranscriptPage(meta *sessionpb.TranscriptPage, turns [][]byte) (EncodedTranscript, error) {
	return encodeTranscript(meta, turns, pageTurnField, pageCompleteField)
}

// EncodeTranscriptSync prepares a sync response whose metadata omits changed turns and completion.
func EncodeTranscriptSync(meta *sessionpb.TranscriptSyncResponse, turns [][]byte) (EncodedTranscript, error) {
	return encodeTranscript(meta, turns, syncChangedTurnField, syncCompleteField)
}

func encodeTranscript(meta proto.Message, turns [][]byte, turnField, completeField protowire.Number) (EncodedTranscript, error) {
	header, err := proto.Marshal(meta)
	if err != nil {
		return EncodedTranscript{}, err
	}
	return EncodedTranscript{header: header, turns: turns, turnField: turnField, completeField: completeField}, nil
}

// Size returns the byte length of the complete Protobuf message.
func (t EncodedTranscript) Size() int {
	size := len(t.header) + protowire.SizeTag(t.completeField) + protowire.SizeVarint(1)
	for _, turn := range t.turns {
		size += turnFieldSize(t.turnField, len(turn))
	}
	return size
}

// Write writes the completion field only after every turn has been written.
func (t EncodedTranscript) Write(w io.Writer) error {
	if _, err := w.Write(t.header); err != nil {
		return err
	}
	var prefix [2 * binary.MaxVarintLen64]byte
	for _, turn := range t.turns {
		field := appendTurnFieldPrefix(prefix[:0], t.turnField, len(turn))
		if _, err := w.Write(field); err != nil {
			return err
		}
		if _, err := w.Write(turn); err != nil {
			return err
		}
	}
	// A valid Protobuf field prefix may omit turns.
	tag := protowire.AppendTag(prefix[:0], t.completeField, protowire.VarintType)
	_, err := w.Write(protowire.AppendVarint(tag, 1))
	return err
}

func turnFieldSize(field protowire.Number, size int) int {
	return protowire.SizeTag(field) + protowire.SizeBytes(size)
}

func appendTurnFieldPrefix(dst []byte, field protowire.Number, size int) []byte {
	tag := protowire.AppendTag(dst, field, protowire.BytesType)
	return protowire.AppendVarint(tag, uint64(size))
}

package sessiontransfer

import (
	"bytes"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/OXeu/shinona/internal/adapter/sessiontransfer/sessionpb"
)

func TestEncodedTranscriptCompletion(t *testing.T) {
	first := &sessionpb.Turn{Id: "first"}
	second := &sessionpb.Turn{Id: "second", Output: strings.Repeat("x", 256)}
	turns := make([][]byte, 0, 2)
	for _, turn := range []*sessionpb.Turn{first, second} {
		body, err := proto.Marshal(turn)
		if err != nil {
			t.Fatal(err)
		}
		turns = append(turns, body)
	}

	type transcript interface {
		proto.Message
		GetComplete() bool
	}
	for _, tt := range []struct {
		name   string
		encode func() (EncodedTranscript, error)
		target transcript
		want   transcript
	}{
		{
			name: "page",
			encode: func() (EncodedTranscript, error) {
				return EncodeTranscriptPage(&sessionpb.TranscriptPage{EarlierTurn: first}, turns)
			},
			target: &sessionpb.TranscriptPage{},
			want:   &sessionpb.TranscriptPage{EarlierTurn: first, Turns: []*sessionpb.Turn{first, second}, Complete: true},
		},
		{
			name: "sync",
			encode: func() (EncodedTranscript, error) {
				return EncodeTranscriptSync(&sessionpb.TranscriptSyncResponse{TurnIds: []string{"first", "second"}}, turns)
			},
			target: &sessionpb.TranscriptSyncResponse{},
			want: &sessionpb.TranscriptSyncResponse{
				TurnIds: []string{"first", "second"}, ChangedTurns: []*sessionpb.Turn{first, second}, Complete: true,
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			encoded, err := tt.encode()
			if err != nil {
				t.Fatal(err)
			}
			var buffer bytes.Buffer
			if err := encoded.Write(&buffer); err != nil {
				t.Fatal(err)
			}
			raw := buffer.Bytes()
			if len(raw) != encoded.Size() {
				t.Fatalf("encoded size = %d, want %d", encoded.Size(), len(raw))
			}
			for offset := 0; offset < len(raw); {
				_, _, size := protowire.ConsumeField(raw[offset:])
				if size <= 0 {
					t.Fatalf("invalid field at byte %d: %v", offset, protowire.ParseError(size))
				}
				offset += size
				if err := proto.Unmarshal(raw[:offset], tt.target); err != nil {
					t.Fatalf("decode prefix at byte %d: %v", offset, err)
				}
				if tt.target.GetComplete() != (offset == len(raw)) {
					t.Fatalf("unexpected completion flag at byte %d of %d", offset, len(raw))
				}
			}
			if !proto.Equal(tt.want, tt.target) {
				t.Errorf("decoded transcript = %v, want %v", tt.target, tt.want)
			}
		})
	}
}

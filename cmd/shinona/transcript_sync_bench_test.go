package main

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/OXeu/shinona/internal/adapter/demo"
	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/adapter/sessiontransfer/sessionpb"
	"github.com/OXeu/shinona/internal/run"
)

func benchmarkTranscriptSync(b *testing.B) {
	a := newCoreBenchmarkAPI(b, demo.Agent{})
	session := a.seedBenchmarkTranscript(b, 120, 48)
	page, err := a.service.TranscriptPage(b.Context(), a.owner, session, 0)
	if err != nil || len(page.Turns) != run.TranscriptPageSize {
		b.Fatalf("read sync fixture: %v", err)
	}
	knownAll := make([]*sessionpb.TurnVersion, 0, len(page.Turns))
	for _, turn := range page.Turns {
		knownAll = append(knownAll, &sessionpb.TurnVersion{
			Id: turn.ID, UpdatedAt: turn.UpdatedAt.Format(time.RFC3339Nano), Status: string(turn.Status),
		})
	}
	latest := page.Turns[len(page.Turns)-1].ID
	path := benchmarkSessionPath(session) + "/transcript"
	headers := http.Header{"Content-Type": {httpserver.ProtobufMediaType}}
	for _, mode := range []struct {
		name  string
		known []*sessionpb.TurnVersion
	}{
		{"Full", nil},
		{"Incremental", knownAll[:len(knownAll)-1]},
		{"Unchanged", knownAll},
	} {
		b.Run(mode.name, func(b *testing.B) {
			payload, err := proto.Marshal(&sessionpb.TranscriptSyncRequest{KnownTurns: mode.known})
			if err != nil {
				b.Fatal(err)
			}
			wantChanged := len(page.Turns) - len(mode.known)
			benchmarkReadRequests(b, func(ctx context.Context) (benchmarkResponse, error) {
				reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
				defer cancel()
				response, err := a.measuredRequest(reqCtx, a.Client(), http.MethodPost, path, payload, http.StatusOK, headers)
				if err != nil {
					return response, err
				}
				if response.header.Get("Content-Type") != httpserver.ProtobufMediaType {
					return response, fmt.Errorf("unexpected sync content type: %s", response.header.Get("Content-Type"))
				}
				var sync sessionpb.TranscriptSyncResponse
				if err := proto.Unmarshal(response.body, &sync); err != nil {
					return response, err
				}
				if !sync.Complete || sync.SandboxSettings == nil ||
					sync.StopCode != sessionpb.TranscriptStopCode_TRANSCRIPT_STOP_IDLE ||
					len(sync.TurnIds) != len(page.Turns) || len(sync.ChangedTurns) != wantChanged ||
					(wantChanged > 0 && sync.ChangedTurns[wantChanged-1].Id != latest) {
					return response, fmt.Errorf("unexpected %s sync: complete=%t, stop=%v, turns=%d, changed=%d",
						mode.name, sync.Complete, sync.StopCode, len(sync.TurnIds), len(sync.ChangedTurns))
				}
				return response, nil
			})
		})
	}
}

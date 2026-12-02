package timing

import (
	"context"
	"testing"
	"time"
)

func TestWithoutRecorder(t *testing.T) {
	type contextKey struct{}
	ctx, request := WithRecorder(context.WithValue(t.Context(), contextKey{}, "value"))
	detached := WithoutRecorder(ctx)
	if detached.Value(contextKey{}) != "value" {
		t.Fatal("detaching the recorder dropped the parent context value")
	}
	Start(detached, "start")()
	Since(detached, "since", time.Now())
	background, recorder := WithRecorder(detached)
	Start(background, "background")()
	recorder.Publish(detached)
	if got := request.Metrics(); got == nil || len(got) != 0 {
		t.Fatalf("detached request metrics = %#v, want a non-nil empty slice", got)
	}
	Start(ctx, "request")()
	if got := request.Metrics(); len(got) != 1 || got[0].Name != "request" {
		t.Fatalf("request recorder changed: %+v", got)
	}
}

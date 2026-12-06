package notify

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/OXeu/shinona/internal/adapter/httpclient"
)

func TestWebPushPrivateEndpointsForOwner(t *testing.T) {
	s := testWebPushService(t)
	s.AllowPrivateForOwner = func(_ context.Context, owner string) bool { return owner == testOwner }
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()
	ctx := t.Context()
	input, _, _ := testWebPushKeys(t)
	input.Endpoint = server.URL + "/subscription"
	subscription, err := s.SubscribeWebPush(ctx, testOwner, input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.postWebPush(ctx, subscription, []byte("test")); err != nil {
		t.Fatalf("allowed Web Push delivery: %v", err)
	}
	if _, err := s.SubscribeWebPush(ctx, otherOwner, input); !errors.Is(err, httpclient.ErrPrivateEndpoint) {
		t.Fatalf("disallowed subscription: %v", err)
	}
	subscription.OwnerID = otherOwner
	if _, err := s.postWebPush(ctx, subscription, []byte("test")); !errors.Is(err, httpclient.ErrPrivateEndpoint) {
		t.Fatalf("disallowed Web Push delivery: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("received %d deliveries, want 1", hits.Load())
	}
}

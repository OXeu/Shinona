package notify

import (
	"context"
	"errors"
	"testing"

	"github.com/OXeu/shinona/internal/adapter/httpclient"
)

func TestPrivateEndpointPolicyForOwner(t *testing.T) {
	s := testWebPushService(t)
	s.AllowPrivateForOwner = func(_ context.Context, owner string) bool { return owner == testOwner }
	ctx := t.Context()
	for _, input := range []CreateChannelInput{
		{Name: "Webhook", Kind: kindWebhook, Endpoint: "http://127.0.0.1:8080"},
		{Name: "SMTP", Kind: kindSMTP, Endpoint: "127.0.0.1:587", Target: emailPair},
	} {
		if _, err := s.CreateChannel(ctx, testOwner, input); err != nil {
			t.Errorf("allowed %s creation: %v", input.Kind, err)
		}
		if _, err := s.CreateChannel(ctx, otherOwner, input); !errors.Is(err, httpclient.ErrPrivateEndpoint) {
			t.Errorf("disallowed %s creation: %v", input.Kind, err)
		}
	}
	input, _, _ := testWebPushKeys(t)
	input.Endpoint = "https://127.0.0.1:8080/push"
	if _, err := s.SubscribeWebPush(ctx, testOwner, input); err != nil {
		t.Errorf("allowed subscription: %v", err)
	}
	if _, err := s.SubscribeWebPush(ctx, otherOwner, input); !errors.Is(err, httpclient.ErrPrivateEndpoint) {
		t.Errorf("disallowed subscription: %v", err)
	}
	if s.deliveryHTTPClient(ctx, testOwner) != privateClient || s.deliveryHTTPClient(ctx, otherOwner) != publicClient ||
		s.deliveryHTTPClient(ctx, "") != publicClient {
		t.Fatal("delivery client selection did not enforce owner policy")
	}
}

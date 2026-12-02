package notify

import (
	json "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDispatchArtifactLinks(t *testing.T) {
	s, _ := testService(t)
	s.AllowPrivateEndpoints = true
	s.Origin = func() string { return "https://shinona.example.test/" }
	const link = "https://shinona.example.test/api/v1/artifacts/summary%20id/download"
	const body = "Finished\n\nArtifacts\n- Report.csv (25 bytes, live workspace)\n  " + link
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var got deliveryMessage
		if err := json.UnmarshalRead(r.Body, &got); err != nil || got.Body != body {
			t.Errorf("external message = %+v, %v", got, err)
		}
	}))
	defer server.Close()
	channel := createTestChannel(t, s, "reports", server.URL, true)
	input := DispatchInput{
		Title: "Scheduled report", Body: "Finished", ChannelNames: []string{channel.Name},
		Artifacts: []ArtifactSummary{{ID: "summary id", Name: "Report.csv", MediaType: "text/csv", SizeBytes: 25}},
	}
	stored, err := s.Dispatch(t.Context(), testOwner, input)
	if err != nil || stored.Body != body || stored.DeliveryStatus != statusSent {
		t.Fatalf("in-app message = %+v, %v", stored, err)
	}
	s.Origin, input.ChannelNames = nil, nil
	if withoutOrigin, err := s.Dispatch(t.Context(), testOwner, input); err != nil ||
		!strings.Contains(withoutOrigin.Body, "Report.csv") || strings.Contains(withoutOrigin.Body, "/download") {
		t.Fatalf("notification without an origin = %+v, %v", withoutOrigin, err)
	}
}

package scfdispatch

import (
	"net/http"
	"testing"
	"time"
)

func TestSignInvoke(t *testing.T) {
	payload := []byte(`{"FunctionName":"step-worker","InvocationType":"Event","ClientContext":"{\"runId\":\"run-1\"}"}`)
	timestamp := time.Unix(1551113065, 0).In(time.FixedZone("UTC+8", 8*60*60))
	const authorization = "TC3-HMAC-SHA256 Credential=sample-secret-id/2019-02-25/scf/tc3_request, " +
		"SignedHeaders=content-type;host, Signature=8b0a0ca368eec82d6e6a9ec03a25fb9e4f126256d98439127ceaf57a921cc194"

	for _, token := range []string{"", "session-token"} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://scf.tencentcloudapi.com:8443/", nil)
		if err != nil {
			t.Fatal(err)
		}
		signInvoke(req, payload, Config{
			SecretID: "sample-secret-id", SecretKey: "sample-secret-key", Region: "ap-guangzhou", SessionToken: token,
		}, timestamp)
		for key, want := range map[string]string{
			"Authorization":  authorization,
			"Content-Type":   "application/json; charset=utf-8",
			"X-TC-Action":    "Invoke",
			"X-TC-Region":    "ap-guangzhou",
			"X-TC-Timestamp": "1551113065",
			"X-TC-Version":   "2018-04-16",
			"X-TC-Token":     token,
		} {
			if got := req.Header.Get(key); got != want {
				t.Errorf("%s = %q, want %q", key, got, want)
			}
		}
		if _, hasToken := req.Header[http.CanonicalHeaderKey("X-TC-Token")]; hasToken != (token != "") {
			t.Errorf("token header presence = %t with token %q", hasToken, token)
		}
	}
}

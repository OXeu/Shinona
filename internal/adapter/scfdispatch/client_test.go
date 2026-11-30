package scfdispatch

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/OXeu/shinona/internal/run"
)

const invokeSuccess = `{"Response":{"RequestId":"request-1"}}`

type scfRoundTripper func(*http.Request) (*http.Response, error)

func (f scfRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func testConfig() Config {
	return Config{
		FunctionName: "step-worker", Region: "ap-guangzhou",
		SecretID: "AKIDTestSCFCredential", SecretKey: "test-secret-key", SessionToken: "test-session-token",
	}
}

func TestConfigFromEnv(t *testing.T) {
	values := map[string]string{
		"SHINONA_SCF_STEP_FUNCTION": "worker",
		"SHINONA_SCF_QUALIFIER":     "production",
		"TENCENTCLOUD_REGION":       "ap-shanghai",
		"TENCENTCLOUD_SECRET_ID":    "cloud-id",
		"TENCENTCLOUD_SECRET_KEY":   "cloud-key",
		"TENCENTCLOUD_SESSIONTOKEN": "cloud-token",
	}
	lookup := func(key string) (string, bool) {
		value, ok := values[key]
		return value, ok
	}
	want := Config{
		FunctionName: "worker", Qualifier: "production", Namespace: "default", Region: "ap-shanghai",
		SecretID: "cloud-id", SecretKey: "cloud-key", SessionToken: "cloud-token",
		Endpoint: "https://scf.tencentcloudapi.com",
	}
	if got := ConfigFromEnv(lookup); got != want {
		t.Fatalf("fallback configuration = %+v, want %+v", got, want)
	}
	values["SHINONA_SCF_REGION"] = " ap-guangzhou "
	values["SHINONA_SCF_NAMESPACE"] = "shinona"
	values["SHINONA_SCF_SECRET_ID"] = "override-id"
	values["SHINONA_SCF_SECRET_KEY"] = "override-key"
	values["SHINONA_SCF_ENDPOINT"] = "https://scf.example.com"
	want.Region, want.Namespace, want.Endpoint = "ap-guangzhou", "shinona", "https://scf.example.com"
	want.SecretID, want.SecretKey, want.SessionToken = "override-id", "override-key", ""
	// Static SHINONA_SCF_* keys must not pair with a container's TENCENTCLOUD_SESSIONTOKEN.
	if got := ConfigFromEnv(lookup); got != want {
		t.Fatalf("static override without token = %+v, want %+v", got, want)
	}
	values["SHINONA_SCF_SESSION_TOKEN"] = "override-token"
	want.SessionToken = "override-token"
	if got := ConfigFromEnv(lookup); got != want {
		t.Fatalf("override configuration = %+v, want %+v", got, want)
	}
}

func TestDispatchStepOmitsTokenForStaticOverride(t *testing.T) {
	values := map[string]string{
		"SHINONA_SCF_STEP_FUNCTION": "worker",
		"SHINONA_SCF_SECRET_ID":     "static-id",
		"SHINONA_SCF_SECRET_KEY":    "static-key",
		"TENCENTCLOUD_SECRETID":     "cam-id",
		"TENCENTCLOUD_SECRETKEY":    "cam-key",
		"TENCENTCLOUD_SESSIONTOKEN": "cam-token",
	}
	config := ConfigFromEnv(func(key string) (string, bool) {
		v, ok := values[key]
		return v, ok
	})
	var gotTokenHeader bool
	config.HTTPClient = &http.Client{Transport: scfRoundTripper(func(req *http.Request) (*http.Response, error) {
		_, gotTokenHeader = req.Header["X-Tc-Token"]
		return invokeTestResponse(http.StatusOK, invokeSuccess), nil
	})}
	dispatcher, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := dispatcher.DispatchStep(t.Context(), run.StepEvent{RunID: "run-1"}); err != nil {
		t.Fatal(err)
	}
	if gotTokenHeader {
		t.Fatal("X-TC-Token was sent when static SHINONA_SCF_* credentials were configured")
	}
}

func TestDispatchStepWireRequest(t *testing.T) {
	for _, namespace := range []string{"", "shinona"} {
		t.Run("namespace="+namespace, func(t *testing.T) {
			config := testConfig()
			config.Namespace = namespace
			if namespace != "" {
				config.Qualifier = "production"
			}
			called := false
			config.HTTPClient = &http.Client{Transport: scfRoundTripper(func(req *http.Request) (*http.Response, error) {
				called = true
				defer req.Body.Close()
				if req.Method != http.MethodPost || req.URL.RequestURI() != "/" || req.Host != "scf.tencentcloudapi.com" {
					t.Errorf("request = %s %s, host %s", req.Method, req.URL, req.Host)
				}
				if req.Header.Get("X-TC-Action") != "Invoke" || req.Header.Get("X-TC-Token") != config.SessionToken {
					t.Error("missing Invoke action or session token")
				}
				var fields map[string]json.RawMessage
				if err := json.NewDecoder(req.Body).Decode(&fields); err != nil {
					t.Fatal(err)
				}
				expected := map[string]string{
					"FunctionName": config.FunctionName, "InvocationType": "Event", "ClientContext": `{"runId":"run-1"}`,
				}
				if namespace != "" {
					expected["Namespace"] = namespace
					expected["Qualifier"] = config.Qualifier
				}
				if len(fields) != len(expected) {
					t.Errorf("request fields = %v", fields)
				}
				for key, want := range expected {
					var got string
					if err := json.Unmarshal(fields[key], &got); err != nil || got != want {
						t.Errorf("%s = %q, want %q, error %v", key, got, want, err)
					}
				}
				return invokeTestResponse(http.StatusOK, invokeSuccess), nil
			})}
			dispatcher, err := New(config)
			if err != nil {
				t.Fatal(err)
			}
			if err := dispatcher.DispatchStep(t.Context(), run.StepEvent{RunID: "run-1"}); err != nil || !called {
				t.Fatalf("DispatchStep error = %v, transport called = %t", err, called)
			}
		})
	}
}

func TestDispatchStepRetriesAndRedacts(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		fails   int
		wantErr string
	}{
		{"HTTP 5xx", http.StatusBadGateway, "not JSON", 2, ""},
		{"transport", 0, "", 2, ""},
		{"internal error", http.StatusOK, `{"Response":{"Error":{"Code":"InternalError.SCF"}}}`, 2, ""},
		{"throttled", http.StatusTooManyRequests, `{"Response":{"Error":{"Code":"RequestLimitExceeded"}}}`, 2, ""},
		{"limit exceeded", http.StatusOK, `{"Response":{"Error":{"Code":"LimitExceeded"}}}`, 2, ""},
		{"exhausted", http.StatusServiceUnavailable, "", 3, "HTTP 503"},
		{"transport exhausted", 0, "", 3, "HTTP transport failed"},
		{"denied", http.StatusOK, `{"Response":{"Error":{"Code":"AuthFailure",` +
			`"Message":"AKIDTestSCFCredential test-secret-key test-session-token"}}}`, 1, "AuthFailure"},
		{"reflected error code", http.StatusOK, `{"Response":{"Error":{"Code":"AKIDTestSCFCredential"}}}`, 1, "API error"},
		{"unrecognized response", http.StatusOK, `{"Response":{}}`, 1, "invalid SCF Invoke response"},
		{"redirect", http.StatusTemporaryRedirect, "", 1, "HTTP 307"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := testConfig()
			attempts := 0
			config.HTTPClient = &http.Client{Transport: scfRoundTripper(func(req *http.Request) (*http.Response, error) {
				defer req.Body.Close()
				attempts++
				if attempts > tc.fails {
					return invokeTestResponse(http.StatusOK, invokeSuccess), nil
				}
				if tc.status == 0 {
					return nil, errors.New("transport echoed " + config.SecretID + config.SecretKey + config.SessionToken)
				}
				resp := invokeTestResponse(tc.status, tc.body)
				resp.Header.Set("Location", "https://other.example.com/")
				return resp, nil
			})}
			dispatcher, err := New(config)
			if err != nil {
				t.Fatal(err)
			}
			err = dispatcher.DispatchStep(t.Context(), run.StepEvent{RunID: "run-1"})
			wantAttempts := tc.fails
			if tc.wantErr == "" {
				wantAttempts++
				if err != nil {
					t.Fatal(err)
				}
			} else {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("DispatchStep error = %v, want %q", err, tc.wantErr)
				}
				for _, secret := range []string{config.SecretID, config.SecretKey, config.SessionToken} {
					if strings.Contains(err.Error(), secret) {
						t.Error("SCF credentials leaked in error")
					}
				}
			}
			if attempts != wantAttempts {
				t.Errorf("attempts = %d, want %d", attempts, wantAttempts)
			}
		})
	}
}

func TestDispatchStepStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	config := testConfig()
	attempts := 0
	config.HTTPClient = &http.Client{Transport: scfRoundTripper(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		attempts++
		cancel()
		return invokeTestResponse(http.StatusServiceUnavailable, ""), nil
	})}
	dispatcher, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	err = dispatcher.DispatchStep(ctx, run.StepEvent{RunID: "run-1"})
	if !errors.Is(err, context.Canceled) || attempts != 1 {
		t.Fatalf("DispatchStep error = %v after %d attempts", err, attempts)
	}
}

func TestDispatchStepRetriesAgainstHTTPServer(t *testing.T) {
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp4", "127.0.0.1:0")
	if errors.Is(err, syscall.EPERM) {
		t.Skip("sandbox disallows TCP loopback")
	}
	if err != nil {
		t.Fatal(err)
	}
	var attempts atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost || req.URL.Path != "/" || req.Header.Get("X-TC-Action") != "Invoke" {
			t.Errorf("unexpected request %s %s", req.Method, req.URL)
		}
		if attempts.Add(1) < 3 {
			http.Error(w, "temporary failure", http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(w, invokeSuccess)
	})
	server := &httptest.Server{Listener: listener, Config: &http.Server{Handler: handler}}
	server.Start()
	defer server.Close()
	config := testConfig()
	config.Endpoint = server.URL
	config.HTTPClient = server.Client()
	dispatcher, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := dispatcher.DispatchStep(t.Context(), run.StepEvent{RunID: "run-1"}); err != nil {
		t.Fatal(err)
	}
	if got := attempts.Load(); got != 3 {
		t.Errorf("attempts = %d, want 3", got)
	}
}

func invokeTestResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

package webhook

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/pinagent"
)

func TestBearerAuthentication(t *testing.T) {
	f := newFixture()
	issued := f.create(t, CreateInput{Name: "Bearer", SecretMode: "bearer"})
	for _, invalid := range []string{"", "Basic " + issued.Secret, "Bearer wrong", "Bearer " + issued.Secret + "x"} {
		assertHTTP(t, f.post(issued.URL, "", http.Header{"Authorization": {invalid}}),
			http.StatusUnauthorized, "WEBHOOK_UNAUTHORIZED")
	}
	assertHTTP(t, f.post(issued.URL, "", http.Header{"Authorization": {"Bearer " + issued.Secret}}), http.StatusAccepted, "")
	turns := f.submitter.submitted()
	if len(turns) != 2 || turns[0].System.CallCount != 1 {
		t.Fatalf("invalid requests should leave the one-shot webhook armed: %+v", turns)
	}
}

func TestHMACAuthentication(t *testing.T) {
	f := newFixture()
	issued := f.create(t, CreateInput{Name: "Signed", SecretMode: "hmac", MaxCalls: new(int64(0))})
	const body = `{"a": "x"}`
	timestamp := strconv.FormatInt(f.service.now().Unix(), 10)
	valid := signatureHeaders(t, issued.Secret, timestamp, body)
	invalidHex := valid.Clone()
	invalidHex.Set("X-Shinona-Signature", "sha256="+strings.Repeat("z", 64))
	noPrefix := valid.Clone()
	noPrefix.Set("X-Shinona-Signature", strings.TrimPrefix(valid.Get("X-Shinona-Signature"), "sha256="))
	stale := strconv.FormatInt(f.service.now().Add(-5*time.Minute-time.Second).Unix(), 10)
	future := strconv.FormatInt(f.service.now().Add(5*time.Minute+time.Second).Unix(), 10)
	for _, example := range []struct {
		name    string
		body    string
		headers http.Header
	}{
		{"missing signature", body, http.Header{"X-Shinona-Timestamp": {timestamp}}},
		{"invalid hex", body, invalidHex},
		{"missing prefix", body, noPrefix},
		{"wrong secret", body, signatureHeaders(t, "wrong", timestamp, body)},
		{"wrong body", body + "\n", valid},
		{"stale", body, signatureHeaders(t, issued.Secret, stale, body)},
		{"future", body, signatureHeaders(t, issued.Secret, future, body)},
		{"invalid timestamp", body, signatureHeaders(t, issued.Secret, "invalid", body)},
	} {
		t.Run(example.name, func(t *testing.T) {
			assertHTTP(t, f.post(issued.URL, example.body, example.headers), http.StatusUnauthorized, "WEBHOOK_UNAUTHORIZED")
		})
	}
	for _, offset := range []time.Duration{-5 * time.Minute, 0, 5 * time.Minute} {
		ts := strconv.FormatInt(f.service.now().Add(offset).Unix(), 10)
		assertHTTP(t, f.post(issued.URL, body, signatureHeaders(t, issued.Secret, ts, body)), http.StatusAccepted, "")
	}
	if turns := f.submitter.submitted(); len(turns) != 3 || turns[0].Text != body || turns[2].System.CallCount != 3 {
		t.Fatalf("unexpected deliveries: %+v", turns)
	}
}

func signatureHeaders(t *testing.T, secret, timestamp, body string) http.Header {
	t.Helper()
	mac := hmac.New(sha256.New, []byte(secret))
	if _, err := fmt.Fprintf(mac, "%s.%s", timestamp, body); err != nil {
		t.Fatal(err)
	}
	return http.Header{
		"X-Shinona-Timestamp": {timestamp},
		"X-Shinona-Signature": {fmt.Sprintf("sha256=%x", mac.Sum(nil))},
	}
}

func TestPayloadLimit(t *testing.T) {
	f := newFixture()
	issued := f.create(t, CreateInput{Name: "Bounded"})
	body := strings.Repeat("a", int(MaxBodyBytes))
	assertHTTP(t, f.post(issued.URL, body+"a", nil), http.StatusRequestEntityTooLarge, "WEBHOOK_PAYLOAD_TOO_LARGE")
	assertHTTP(t, f.post(issued.URL, body, nil), http.StatusAccepted, "")
}

func TestOversizedWebhookClosesHTTPConnection(t *testing.T) {
	f := newFixture()
	serverConn, clientConn := net.Pipe()
	defer func() { _ = serverConn.Close() }()
	defer func() { _ = clientConn.Close() }()
	listener := &webhookPipeListener{conn: serverConn, addr: serverConn.LocalAddr()}
	server := &http.Server{Handler: httpserver.ServerTiming(f.router)}
	go func() { _ = server.Serve(listener) }()
	transport := &http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) { return clientConn, nil },
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}

	body := strings.NewReader(strings.Repeat("a", int(MaxBodyBytes)+1))
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://webhook.test"+hookPath+"unused", body)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusRequestEntityTooLarge || !response.Close {
		t.Fatalf("oversized webhook: status = %d, connection close = %t, want 413 and connection close",
			response.StatusCode, response.Close)
	}
}

// webhookPipeListener serves one in-memory HTTP connection.
type webhookPipeListener struct {
	conn net.Conn
	addr net.Addr
}

func (l *webhookPipeListener) Accept() (net.Conn, error) {
	if l.conn == nil {
		return nil, net.ErrClosed
	}
	conn := l.conn
	l.conn = nil
	return conn, nil
}

func (l *webhookPipeListener) Close() error   { return nil }
func (l *webhookPipeListener) Addr() net.Addr { return l.addr }

func TestDisabledPlugin(t *testing.T) {
	f := newFixture()
	issued := f.create(t, CreateInput{Name: "Existing"})
	disabled := f.agent
	disabled.EnabledPlugins = nil
	f.service.Agents = testAgentStore{agent: disabled}
	assertHTTP(t, f.post(issued.URL, "", nil), http.StatusForbidden, "WEBHOOK_DISABLED")
	tool := f.service.Tools(disabled.OwnerID, disabled.ID)[0]
	if _, err := tool.Execute(t.Context(), map[string]any{"action": "create", "name": "Blocked"}); !errors.Is(err, pinagent.ErrDisabled) {
		t.Fatalf("tool create with plugin disabled: %v", err)
	}
	if turns := f.submitter.submitted(); len(turns) != 0 {
		t.Fatalf("disabled agent had submissions: %+v", turns)
	}
}

func TestConcurrentPostsToOneShotWebhook(t *testing.T) {
	f := newFixture()
	issued := f.create(t, CreateInput{Name: "One shot"})
	const requests = 12
	start, statuses := make(chan struct{}), make(chan int, requests)
	for range requests {
		go func() {
			<-start
			statuses <- f.post(issued.URL, "concurrent", nil).Code
		}()
	}
	close(start)
	accepted := 0
	for range requests {
		switch status := <-statuses; status {
		case http.StatusAccepted:
			accepted++
		case http.StatusNotFound:
		default:
			t.Errorf("unexpected trigger status %d", status)
		}
	}
	turns := f.submitter.submitted()
	if accepted != 1 || len(turns) != 2 || turns[0].System.Kind != "webhook" || turns[1].System.Reason != "call_limit_reached" {
		t.Fatalf("accepted %d requests, delivered %+v", accepted, turns)
	}
}

func TestPromptSectionIncludesSchedulingInstructions(t *testing.T) {
	prompt := PromptSection()
	for _, instruction := range []string{
		`webhook(action="create", name=..., max_calls=0, timeout_seconds=0)`,
		"crontab inside the sandbox", "cron service is running", `curl -fsS -X POST "<url>"`,
		`nohup sh -c 'sleep <seconds>`, "asynchronous timeout", `<system-message type="webhook-destroyed">`,
	} {
		if !strings.Contains(prompt, instruction) {
			t.Errorf("prompt is missing %q", instruction)
		}
	}
}

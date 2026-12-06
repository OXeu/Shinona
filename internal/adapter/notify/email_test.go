package notify

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/textproto"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/adapter/httpclient"
	"github.com/OXeu/shinona/internal/pinagent"
)

const (
	senderEmail    = "sender@example.test"
	recipientEmail = "recipient@example.test"
	emailPair      = senderEmail + "|" + recipientEmail
	emailJSON      = `{"from":"sender@example.test","to":"recipient@example.test"}`
)

func TestResendEmailDelivery(t *testing.T) {
	s, _ := testService(t)
	s.AllowPrivateEndpoints = true
	const key = "re_fixture"
	const link = "https://shinona.example.test/sessions/1?a=1&b=2"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/emails" || r.Header.Get("Authorization") != "Bearer "+key ||
			r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected Resend request: %s %s, headers %v", r.Method, r.URL, r.Header)
		}
		var payload resendEmail
		if err := json.UnmarshalRead(r.Body, &payload); err != nil {
			t.Error(err)
		}
		wantText := "[WARN] Report\n<details>\n" + link
		wantHTML := "<pre>[WARN] Report\n&lt;details&gt;\nhttps://shinona.example.test/sessions/1?a=1&amp;b=2</pre>"
		if payload.From != senderEmail || !slices.Equal(payload.To, []string{recipientEmail}) ||
			payload.Subject != "Report" || payload.Text != wantText || payload.HTML != wantHTML {
			t.Errorf("unexpected Resend payload: %+v", payload)
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	channel, err := s.CreateChannel(t.Context(), testOwner, CreateChannelInput{
		Name: "Resend", Kind: kindResend, Endpoint: server.URL + "/v1/", Secret: key, Target: emailJSON, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	assertRedactedChannel(t, channel, key)
	n, err := s.Dispatch(t.Context(), testOwner, DispatchInput{
		Title: "Report", Body: "<details>", SessionURL: link, Severity: severityWarn, External: true,
	})
	if err != nil || n.DeliveryStatus != statusSent {
		t.Fatalf("Resend delivery status = %q, error = %v", n.DeliveryStatus, err)
	}
}

func TestResendEmailValidation(t *testing.T) {
	s, store := testService(t)
	ctx := t.Context()
	input := CreateChannelInput{Name: "Resend", Kind: kindResend, Target: emailPair, Secret: "re_fixture"}
	ch, err := s.CreateChannel(ctx, testOwner, input)
	if err != nil || ch.Endpoint != resendEndpoint {
		t.Fatalf("Resend default endpoint = %q, error = %v", ch.Endpoint, err)
	}
	for _, invalid := range []UpdateChannelInput{
		{Target: new(recipientEmail)}, {Target: new(senderEmail + "|bad")}, {Target: new("bad|" + recipientEmail)},
		{Target: new(`{"from":"sender@example.test","to":"recipient@example.test","extra":true}`)},
		{Target: new(`{"to":"recipient@example.test"}`)}, {Target: new(`{"from":"sender@example.test","to":"a@b.test\r\nBcc: c@d.test"}`)},
		{Secret: new("")}, {Secret: new("key\r\nInjected: yes")},
		{Endpoint: new("http://api.resend.com")},
	} {
		if _, err := s.UpdateChannel(ctx, testOwner, ch.ID, invalid); !errors.Is(err, pinagent.ErrInvalid) {
			t.Errorf("invalid Resend update yielded %v", err)
		}
	}
	for _, endpoint := range []string{"https://127.0.0.1:2345", "https://[::1]", "https://localhost."} {
		input.Endpoint = endpoint
		_, err := s.CreateChannel(ctx, testOwner, input)
		if !errors.Is(err, httpclient.ErrPrivateEndpoint) {
			t.Errorf("Resend endpoint %q yielded %v", endpoint, err)
		}
	}
	legacy, err := store.CreateNotificationChannel(ctx, pinagent.NotificationChannel{
		ID: "legacy-email", OwnerID: testOwner, Name: "legacy email", Kind: kindResend,
		Endpoint: input.Endpoint, Secret: input.Secret, Target: input.Target,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.TestChannel(ctx, testOwner, legacy.ID); !errors.Is(err, httpclient.ErrPrivateEndpoint) {
		t.Errorf("sending to stored private Resend endpoint yielded %v", err)
	}
}

func TestEmailChannelSecretPreservation(t *testing.T) {
	for _, tc := range []struct{ kind, original, same, changed string }{
		{kindResend, "", "https://API.Resend.COM:443/", "https://mail.example.test"},
		{kindSMTP, "mail.example.test", "smtp://MAIL.example.test:587", "smtps://mail.example.test"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			s, store := testService(t)
			ctx := t.Context()
			const secret = "original-secret"
			ch, err := s.CreateChannel(ctx, testOwner, CreateChannelInput{
				Name: "Mail", Kind: tc.kind, Endpoint: tc.original, Target: emailPair, Secret: secret,
			})
			if err != nil {
				t.Fatal(err)
			}
			updated, err := s.UpdateChannel(ctx, testOwner, ch.ID, UpdateChannelInput{Endpoint: &tc.same, Name: new("Renamed")})
			if err != nil || updated.Name != "Renamed" || updated.Endpoint != ch.Endpoint {
				t.Fatalf("canonical endpoint edit = %+v, %v", updated, err)
			}
			assertRedactedChannel(t, updated, secret)
			stored, err := store.GetNotificationChannel(ctx, testOwner, ch.ID)
			if err != nil || stored.Secret != secret {
				t.Fatal("omitted secret was not preserved")
			}
			_, err = s.UpdateChannel(ctx, testOwner, ch.ID, UpdateChannelInput{Endpoint: &tc.changed})
			if !errors.Is(err, pinagent.ErrInvalid) {
				t.Fatalf("changing endpoint without a fresh secret yielded %v", err)
			}
			if tc.kind == kindSMTP {
				cleared, err := s.UpdateChannel(ctx, testOwner, ch.ID, UpdateChannelInput{Secret: new("")})
				if err != nil || cleared.HasSecret {
					t.Fatalf("clearing optional password yielded %+v, %v", cleared, err)
				}
			}
		})
	}
}

func TestSMTPEndpointAndHeaderValidation(t *testing.T) {
	s, _ := testService(t)
	for _, tc := range []struct{ raw, canonical string }{
		{"mail.example.test", "smtp://mail.example.test:587"},
		{"smtp://Mail.Example.test:2525", "smtp://mail.example.test:2525"},
		{"smtps://mail.example.test", "smtps://mail.example.test:465"},
		{"[2606:4700::1111]:587", "smtp://[2606:4700::1111]:587"},
	} {
		u, err := s.endpointURL(t.Context(), testOwner, kindSMTP, tc.raw)
		if err != nil || u.String() != tc.canonical {
			t.Errorf("SMTP endpoint %q = %v, %v", tc.raw, u, err)
		}
	}
	for _, endpoint := range []string{"127.0.0.1:587", "smtps://[::1]", "smtp://localhost."} {
		if _, err := s.endpointURL(t.Context(), testOwner, kindSMTP, endpoint); !errors.Is(err, httpclient.ErrPrivateEndpoint) {
			t.Errorf("private SMTP endpoint %q yielded %v", endpoint, err)
		}
	}
	for _, endpoint := range []string{"", "http://example.test", "smtp://user:pass@example.test", "example.test:0", "example.test:65536"} {
		if _, err := s.endpointURL(t.Context(), testOwner, kindSMTP, endpoint); !errors.Is(err, pinagent.ErrInvalid) {
			t.Errorf("invalid SMTP endpoint %q yielded %v", endpoint, err)
		}
	}
	for _, target := range []string{
		senderEmail + "\r\nBcc: another@example.test|" + recipientEmail,
		emailPair + "\r\n",
		`{"from":"sender@example.test","to":"recipient@example.test","username":"user\r\nAUTH"}`,
	} {
		_, err := s.CreateChannel(t.Context(), testOwner, CreateChannelInput{
			Name: "Injected", Kind: kindSMTP, Target: target, Endpoint: "mail.example.test",
		})
		if !errors.Is(err, pinagent.ErrInvalid) {
			t.Errorf("SMTP header injection yielded %v", err)
		}
	}
	ch := pinagent.NotificationChannel{Kind: kindSMTP, Target: emailPair, Endpoint: "mail.example.test"}
	// Sending rejects a multiline subject before attempting to open a connection.
	result := s.deliver(t.Context(), ch, deliveryMessage{Title: "Report\r\nBcc: hidden@example.test"})
	if !errors.Is(result.err, pinagent.ErrInvalid) {
		t.Errorf("SMTP subject injection yielded %v", result.err)
	}
}

func TestSMTPDelivery(t *testing.T) {
	certServer := httptest.NewTLSServer(nil)
	defer certServer.Close()
	roots := x509.NewCertPool()
	roots.AddCert(certServer.Certificate())
	tlsConfig := certServer.TLS.Clone()
	for _, tc := range []struct{ mode, target, username, password string }{
		{"relay", emailPair, "", ""},
		{"starttls", `{"from":"sender@example.test","to":"recipient@example.test","username":"user"}`, "user", "password"},
		{"implicit", emailPair, senderEmail, "password"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			s, _ := testService(t)
			s.AllowPrivateEndpoints, s.smtpTLSRoots = true, roots
			endpoint, data := fakeSMTPServer(t, tc.mode, tc.username, tc.password, tlsConfig)
			s.SMTPDialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
				if network != "tcp" || address != strings.TrimPrefix(endpoint, "smtps://") {
					return nil, errors.New("unexpected SMTP dial address")
				}
				return (&net.Dialer{}).DialContext(ctx, network, address)
			}
			ch, err := s.CreateChannel(t.Context(), testOwner, CreateChannelInput{
				Name: "SMTP", Kind: kindSMTP, Endpoint: endpoint, Target: tc.target, Secret: tc.password, Enabled: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			n, err := s.Dispatch(t.Context(), testOwner, DispatchInput{Title: "Rapport ☀", Body: "first\n.second", External: true})
			saved, lookupErr := s.GetChannel(t.Context(), testOwner, ch.ID)
			if err != nil || n.DeliveryStatus != statusSent || lookupErr != nil || saved.LastSentAt == nil {
				t.Fatalf("SMTP dispatch status = %q, channel error = %q, errors = %v, %v", n.DeliveryStatus, saved.LastError, err, lookupErr)
			}
			select {
			case msg := <-data:
				checkSMTPMessage(t, msg)
			case <-time.After(5 * time.Second):
				t.Fatal("SMTP server did not receive mail")
			}
		})
	}
}

func checkSMTPMessage(t *testing.T, data []byte) {
	t.Helper()
	message, err := mail.ReadMessage(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(message.Header.Get("Subject"))
	if err != nil || subject != "Rapport ☀" || message.Header.Get("From") != "<"+senderEmail+">" ||
		message.Header.Get("To") != "<"+recipientEmail+">" {
		t.Fatalf("SMTP headers = %v, subject = %q, error = %v", message.Header, subject, err)
	}
	body, err := io.ReadAll(message.Body)
	if err != nil || !strings.Contains(string(body), "first\n.second") {
		t.Fatalf("SMTP body = %q, error = %v", body, err)
	}
}

type smtpExchange struct{ command, reply string }

func fakeSMTPServer(t *testing.T, mode, username, password string, config *tls.Config) (string, <-chan []byte) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	data := make(chan []byte, 1)
	done := make(chan struct{})
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
	})
	go func() {
		defer close(done)
		defer close(data)
		conn, err := listener.Accept()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				t.Error(err)
			}
			return
		}
		defer func() { _ = conn.Close() }()
		if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Error(err)
			return
		}
		body, err := fakeSMTPConversation(conn, mode, username, password, config)
		if err != nil {
			t.Error(err)
			return
		}
		data <- body
	}()
	address := listener.Addr().String()
	if mode == "implicit" {
		address = "smtps://" + address
	}
	return address, data
}

func fakeSMTPConversation(conn net.Conn, mode, username, password string, config *tls.Config) ([]byte, error) {
	if mode == "implicit" {
		conn = tls.Server(conn, config)
	}
	if _, err := io.WriteString(conn, "220 fixture ESMTP\r\n"); err != nil {
		return nil, err
	}
	var script []smtpExchange
	if mode == "starttls" {
		script = append(script, smtpExchange{"EHLO localhost", "250-fixture\r\n250 STARTTLS"}, smtpExchange{"STARTTLS", "220 Ready"})
	}
	if password == "" {
		script = append(script, smtpExchange{"EHLO localhost", "250 fixture"})
	} else {
		auth := base64.StdEncoding.EncodeToString([]byte("\x00" + username + "\x00" + password))
		script = append(script, smtpExchange{"EHLO localhost", "250-fixture\r\n250 AUTH PLAIN"}, smtpExchange{"AUTH PLAIN " + auth, "235 OK"})
	}
	script = append(script,
		smtpExchange{"MAIL FROM:<" + senderEmail + ">", "250 OK"}, smtpExchange{"RCPT TO:<" + recipientEmail + ">", "250 OK"},
		smtpExchange{"DATA", "354 End with dot"}, smtpExchange{"QUIT", "221 Goodbye"},
	)
	reader := bufio.NewReader(conn)
	var body []byte
	for _, exchange := range script {
		line, err := reader.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("reading %s command: %w", strings.Fields(exchange.command)[0], err)
		}
		if line != exchange.command+"\r\n" {
			return nil, fmt.Errorf("unexpected SMTP command while expecting %s", strings.Fields(exchange.command)[0])
		}
		if _, err := io.WriteString(conn, exchange.reply+"\r\n"); err != nil {
			return nil, err
		}
		switch exchange.command {
		case "STARTTLS":
			conn = tls.Server(conn, config)
			reader.Reset(conn)
		case "DATA":
			body, err = textproto.NewReader(reader).ReadDotBytes()
			if err != nil {
				return nil, err
			}
			if _, err := io.WriteString(conn, "250 Accepted\r\n"); err != nil {
				return nil, err
			}
		}
	}
	return body, nil
}

func TestSMTPPrivateEndpointsForOwner(t *testing.T) {
	s, _ := testService(t)
	s.AllowPrivateForOwner = func(_ context.Context, owner string) bool { return owner == testOwner }
	endpoint, messages := fakeSMTPServer(t, "relay", "", "", nil)
	ctx := t.Context()
	input := CreateChannelInput{Name: "Private SMTP", Kind: kindSMTP, Endpoint: endpoint, Target: emailPair}
	ch, err := s.CreateChannel(ctx, testOwner, input)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.sendSMTP(ctx, ch, deliveryMessage{Title: "Test"}); err != nil {
		t.Fatalf("allowed SMTP delivery: %v", err)
	}
	if _, err := s.CreateChannel(ctx, otherOwner, input); !errors.Is(err, httpclient.ErrPrivateEndpoint) {
		t.Fatalf("disallowed SMTP creation: %v", err)
	}
	ch.OwnerID = otherOwner
	if err := s.sendSMTP(ctx, ch, deliveryMessage{Title: "Test"}); !errors.Is(err, httpclient.ErrPrivateEndpoint) {
		t.Fatalf("disallowed SMTP delivery: %v", err)
	}
	conn, err := s.dialSMTP(ctx, otherOwner, endpoint)
	if conn != nil {
		_ = conn.Close()
	}
	if !errors.Is(err, httpclient.ErrPrivateEndpoint) {
		t.Fatalf("disallowed SMTP dial: %v", err)
	}
	select {
	case <-messages:
	case <-time.After(5 * time.Second):
		t.Fatal("SMTP server did not receive mail")
	}
}

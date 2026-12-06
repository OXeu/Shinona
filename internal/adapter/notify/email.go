package notify

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"encoding/json/v2"
	"errors"
	"fmt"
	"html"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/netip"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"

	"github.com/OXeu/shinona/internal/adapter/httpclient"
	"github.com/OXeu/shinona/internal/pinagent"
)

const resendEndpoint = "https://api.resend.com"

type emailTarget struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Username string `json:"username"`
}

func emailTargetFor(kind, raw string) (emailTarget, error) {
	var target emailTarget
	if strings.HasPrefix(strings.TrimSpace(raw), "{") {
		if err := json.Unmarshal([]byte(raw), &target, json.RejectUnknownMembers(true)); err != nil {
			return emailTarget{}, emailTargetError(kind)
		}
	} else if from, to, ok := strings.Cut(raw, "|"); ok {
		target.From, target.To = from, to
	} else {
		target.To = raw
	}

	target.From, target.To = cleanEmailAddress(target.From), cleanEmailAddress(target.To)
	if target.From == "" || target.To == "" || strings.ContainsAny(target.Username, "\r\n\x00") {
		return emailTarget{}, emailTargetError(kind)
	}
	if kind == kindSMTP {
		target.Username = cmp.Or(strings.TrimSpace(target.Username), target.From)
	} else if target.Username != "" {
		return emailTarget{}, emailTargetError(kind)
	}
	return target, nil
}

func emailTargetError(kind string) error {
	if kind == kindSMTP {
		return fmt.Errorf("%w: SMTP target requires valid from and to email addresses "+
			"as from|to or JSON {\"from\":\"...\",\"to\":\"...\",\"username\":\"...\"}; username defaults to from", pinagent.ErrInvalid)
	}
	return fmt.Errorf("%w: Resend target requires valid from and to email addresses "+
		"as from|to or JSON {\"from\":\"...\",\"to\":\"...\"}; a recipient alone is missing a sender", pinagent.ErrInvalid)
}

func cleanEmailAddress(value string) string {
	if strings.ContainsAny(value, "\r\n\x00") {
		return ""
	}
	value = strings.TrimSpace(value)
	address, err := mail.ParseAddress(value)
	if err != nil || len(value) > 254 || address.Name != "" {
		return ""
	}
	if address.Address == value || address.String() == "<"+value+">" {
		return value
	}
	return ""
}

func validateEmailSecret(kind, secret string) error {
	if kind == kindResend && (secret == "" || strings.ContainsFunc(secret, func(r rune) bool { return r < '!' || r > '~' })) {
		return fmt.Errorf("%w: Resend requires an API key without whitespace or control characters", pinagent.ErrInvalid)
	}
	if kind == kindSMTP && strings.ContainsRune(secret, 0) {
		return fmt.Errorf("%w: SMTP password cannot contain a NUL character", pinagent.ErrInvalid)
	}
	return nil
}

func canonicalSMTPEndpoint(raw string) (*url.URL, error) {
	const invalid = "SMTP endpoint must be host[:port], smtp://host[:port], or smtps://host[:port]"
	if !strings.Contains(raw, "://") {
		if ip, err := netip.ParseAddr(raw); err == nil && ip.Is6() {
			raw = "[" + raw + "]"
		}
		raw = "smtp://" + raw
	}
	target, err := url.Parse(raw)
	if err != nil || target.Hostname() == "" || target.User != nil ||
		(target.Scheme != "smtp" && target.Scheme != "smtps") ||
		(target.Path != "" && target.Path != "/") || target.RawQuery != "" || target.ForceQuery || strings.Contains(raw, "#") {
		return nil, fmt.Errorf("%w: %s", pinagent.ErrInvalid, invalid)
	}
	port := target.Port()
	if port == "" && !strings.HasSuffix(target.Host, ":") {
		port = "587"
		if target.Scheme == "smtps" {
			port = "465"
		}
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 {
		return nil, fmt.Errorf("%w: %s", pinagent.ErrInvalid, invalid)
	}
	host := strings.ToLower(target.Hostname())
	if strings.Contains(host, ":") {
		ip, err := netip.ParseAddr(host)
		if err != nil || ip.Zone() != "" {
			return nil, fmt.Errorf("%w: %s", pinagent.ErrInvalid, invalid)
		}
		host = ip.String()
	}
	return &url.URL{Scheme: target.Scheme, Host: net.JoinHostPort(host, strconv.FormatUint(number, 10))}, nil
}

type resendEmail struct {
	From    string   `json:"from"`
	To      []string `json:"to"`
	Subject string   `json:"subject"`
	Text    string   `json:"text"`
	HTML    string   `json:"html"`
}

func resendPayload(raw, subject, text string) (resendEmail, error) {
	target, err := emailTargetFor(kindResend, raw)
	if err != nil {
		return resendEmail{}, err
	}
	if err := validateEmailSubject(subject); err != nil {
		return resendEmail{}, err
	}
	return resendEmail{
		From: target.From, To: []string{target.To}, Subject: subject, Text: text,
		HTML: "<pre>" + html.EscapeString(text) + "</pre>",
	}, nil
}

func validateEmailSubject(subject string) error {
	if strings.ContainsAny(subject, "\r\n\x00") {
		return fmt.Errorf("%w: email subject contains a forbidden control character", pinagent.ErrInvalid)
	}
	return nil
}

func (s *Service) sendSMTP(ctx context.Context, ch pinagent.NotificationChannel, message deliveryMessage) error {
	endpoint, err := s.endpointURL(ctx, ch.OwnerID, ch.Kind, ch.Endpoint)
	if err != nil {
		return err
	}
	target, err := emailTargetFor(kindSMTP, ch.Target)
	if err != nil {
		return err
	}
	if err := validateEmailSecret(ch.Kind, ch.Secret); err != nil {
		return err
	}
	data, err := smtpMessage(target, message)
	if err != nil {
		return err
	}

	conn, err := s.dialSMTP(ctx, ch.OwnerID, endpoint.Host)
	if err != nil {
		return smtpFailure(ctx, "connection", err)
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return smtpFailure(ctx, "connection", err)
		}
	}

	config := &tls.Config{ServerName: endpoint.Hostname(), RootCAs: s.smtpTLSRoots, MinVersion: tls.VersionTLS12}
	client, err := openSMTP(ctx, conn, endpoint.Scheme, config)
	if err != nil {
		return err
	}
	return submitSMTP(ctx, client, target, endpoint.Hostname(), ch.Secret, data)
}

func (s *Service) dialSMTP(ctx context.Context, owner, address string) (net.Conn, error) {
	if !s.allowsPrivate(ctx, owner) {
		return httpclient.DialPublic(ctx, "tcp", address)
	}
	if s.SMTPDialContext != nil {
		return s.SMTPDialContext(ctx, "tcp", address)
	}
	return (&net.Dialer{Timeout: deliveryTimeout}).DialContext(ctx, "tcp", address)
}

func openSMTP(ctx context.Context, conn net.Conn, scheme string, config *tls.Config) (*smtp.Client, error) {
	if scheme == "smtps" {
		secure := tls.Client(conn, config)
		if err := secure.HandshakeContext(ctx); err != nil {
			return nil, smtpFailure(ctx, "TLS handshake", err)
		}
		conn = secure
	}
	client, err := smtp.NewClient(conn, config.ServerName)
	if err != nil {
		return nil, smtpFailure(ctx, "greeting", err)
	}
	if err := client.Hello("localhost"); err != nil {
		return nil, smtpFailure(ctx, "EHLO", err)
	}
	if _, secure := client.TLSConnectionState(); !secure {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(config); err != nil {
				return nil, smtpFailure(ctx, "STARTTLS", err)
			}
		}
	}
	return client, nil
}

func submitSMTP(ctx context.Context, client *smtp.Client, target emailTarget, host, password string, data []byte) error {
	if password != "" {
		if _, ok := client.TLSConnectionState(); !ok {
			return errors.New("SMTP authentication requires TLS")
		}
		if err := client.Auth(smtp.PlainAuth("", target.Username, password, host)); err != nil {
			return smtpFailure(ctx, "authentication", err)
		}
	}
	if err := client.Mail(target.From); err != nil {
		return smtpFailure(ctx, "MAIL FROM", err)
	}
	if err := client.Rcpt(target.To); err != nil {
		return smtpFailure(ctx, "RCPT TO", err)
	}
	writer, err := client.Data()
	if err != nil {
		return smtpFailure(ctx, "DATA", err)
	}
	if _, err := writer.Write(data); err != nil {
		return smtpFailure(ctx, "message write", err)
	}
	if err := writer.Close(); err != nil {
		return smtpFailure(ctx, "message acceptance", err)
	}
	_ = client.Quit()
	return nil
}

func smtpMessage(target emailTarget, message deliveryMessage) ([]byte, error) {
	if err := validateEmailSubject(message.Title); err != nil {
		return nil, err
	}
	var data bytes.Buffer
	fmt.Fprintf(&data, "From: <%s>\r\nTo: <%s>\r\nSubject: %s\r\n", target.From, target.To, mime.QEncoding.Encode("UTF-8", message.Title))
	fmt.Fprintf(&data, "Date: %s\r\n", message.CreatedAt.Format("Mon, 02 Jan 2006 15:04:05 -0700"))
	data.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
	writer := quotedprintable.NewWriter(&data)
	if _, err := writer.Write([]byte(formatMessage(message))); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return data.Bytes(), nil
}

func smtpFailure(ctx context.Context, operation string, err error) error {
	// Provider replies may echo addresses, credentials, or message content.
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, httpclient.ErrPrivateEndpoint) {
		return httpclient.ErrPrivateEndpoint
	}
	return fmt.Errorf("SMTP %s failed", operation)
}

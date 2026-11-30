package scfdispatch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/OXeu/shinona/internal/run"
)

const (
	invokeAttempts       = 3
	initialRetryDelay    = 50 * time.Millisecond
	maxInvokeResponseLen = 64 << 10
)

type Dispatcher struct {
	config Config
	client http.Client
}

var _ run.StepDispatcher = (*Dispatcher)(nil)

func New(config Config) (*Dispatcher, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}
	if config.Region == "" {
		config.Region = defaultRegion
	}
	if config.Endpoint == "" {
		config.Endpoint = defaultEndpoint
	}
	endpoint, err := url.Parse(config.Endpoint)
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil ||
		(endpoint.Scheme != "https" && endpoint.Scheme != "http") ||
		(endpoint.EscapedPath() != "" && endpoint.EscapedPath() != "/") ||
		endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" {
		return nil, errors.New("SHINONA_SCF_ENDPOINT must be an HTTP or HTTPS origin")
	}
	endpoint.Path = "/"
	config.Endpoint = endpoint.String()
	client := http.Client{Timeout: 15 * time.Second}
	if config.HTTPClient != nil {
		client.Transport = config.HTTPClient.Transport
		client.Jar = config.HTTPClient.Jar
		if config.HTTPClient.Timeout > 0 {
			client.Timeout = config.HTTPClient.Timeout
		}
	}
	// A redirect can forward signing headers and changes the signed host or path.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Dispatcher{config: config, client: client}, nil
}

type invokeRequest struct {
	FunctionName   string
	InvocationType string
	ClientContext  string
	Namespace      string `json:",omitempty"`
	Qualifier      string `json:",omitempty"`
}

type invokeResponse struct {
	Response *struct {
		RequestID string `json:"RequestId"`
		Error     *struct {
			Code    string
			Message string
		}
	}
}

func (d *Dispatcher) DispatchStep(ctx context.Context, event run.StepEvent) error {
	contextJSON, err := json.Marshal(event)
	if err != nil {
		return errors.New("encode SCF step event")
	}
	payload, err := json.Marshal(invokeRequest{
		FunctionName: d.config.FunctionName, InvocationType: "Event", ClientContext: string(contextJSON),
		Namespace: d.config.Namespace, Qualifier: d.config.Qualifier,
	})
	if err != nil {
		return errors.New("encode SCF Invoke request")
	}
	retry, err := d.invoke(ctx, payload)
	for attempt := 0; retry && attempt < invokeAttempts-1; attempt++ {
		timer := time.NewTimer(initialRetryDelay << attempt)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		retry, err = d.invoke(ctx, payload)
	}
	return err
}

func (d *Dispatcher) invoke(ctx context.Context, payload []byte) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.config.Endpoint, bytes.NewReader(payload))
	if err != nil {
		return false, errors.New("create SCF Invoke request")
	}
	signInvoke(req, payload, d.config, time.Now())
	resp, err := d.client.Do(req)
	if err != nil {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		return true, errors.New("send SCF Invoke request: HTTP transport failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 && resp.StatusCode < 600 {
		// Consume a bounded body so a healthy connection can be reused on retry.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxInvokeResponseLen))
		if err := ctx.Err(); err != nil {
			return false, err
		}
		return true, fmt.Errorf("SCF Invoke returned HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxInvokeResponseLen+1))
	if err != nil {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		return true, errors.New("read SCF Invoke response: HTTP transport failed")
	}
	var result invokeResponse
	valid := len(raw) <= maxInvokeResponseLen && json.Unmarshal(raw, &result) == nil && result.Response != nil
	if valid && result.Response.Error != nil {
		code := result.Response.Error.Code
		return retryableCode(code), d.invokeError(code)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false, fmt.Errorf("SCF Invoke returned HTTP %d", resp.StatusCode)
	}
	if !valid || result.Response.RequestID == "" {
		return false, errors.New("invalid SCF Invoke response")
	}
	return false, nil
}

func retryableCode(code string) bool {
	base, _, _ := strings.Cut(code, ".")
	switch base {
	case "InternalError", "RequestLimitExceeded", "LimitExceeded":
		return true
	default:
		return false
	}
}

var scfErrorCode = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9.]{0,127}$`)

func (d *Dispatcher) invokeError(code string) error {
	// Provider messages and transport errors can echo credentials. Only expose a safe error code.
	if scfErrorCode.MatchString(code) {
		for _, secret := range []string{d.config.SecretID, d.config.SecretKey, d.config.SessionToken} {
			if secret != "" && strings.Contains(code, secret) {
				return errors.New("SCF Invoke returned an API error")
			}
		}
		return fmt.Errorf("SCF Invoke returned API error %s", code)
	}
	return errors.New("SCF Invoke returned an API error")
}

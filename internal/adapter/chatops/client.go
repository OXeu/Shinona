package chatops

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/OXeu/shinona/internal/adapter/httpclient"
)

func (s *Service) providerClient() *http.Client {
	s.clientOnce.Do(func() {
		const dialTimeout = 5 * time.Second
		transport := httpclient.PublicTransport(dialTimeout, false)
		if s.AllowPrivateEndpoints {
			transport = httpclient.DirectTransport(dialTimeout)
		}
		s.client = httpclient.NoRedirectClient(&http.Client{Transport: transport, Timeout: 15 * time.Second})
	})
	return s.client
}

func (s *Service) requestJSON(ctx context.Context, method, endpoint, bearer string, body io.Reader, result any) error {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil || req.URL.User != nil {
		// Telegram includes the bot token in the URL.
		return errors.New("invalid ChatOps API endpoint")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := s.providerClient().Do(req)
	if err != nil {
		if requestErr, ok := errors.AsType[*url.Error](err); ok {
			err = requestErr.Err
		}
		return fmt.Errorf("ChatOps API request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("ChatOps API returned HTTP %d", resp.StatusCode)
	}
	const responseLimit = 4 << 20
	data, oversized, err := httpclient.ReadBounded(resp.Body, responseLimit)
	if err != nil {
		return fmt.Errorf("read ChatOps API response: %w", err)
	}
	if oversized {
		return errors.New("ChatOps API response is too large")
	}
	if err := json.Unmarshal(data, result); err != nil {
		return errors.New("invalid ChatOps API response")
	}
	return nil
}

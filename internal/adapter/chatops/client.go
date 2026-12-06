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

func (s *Service) providerClient(ctx context.Context, owner string) *http.Client {
	s.clientOnce.Do(func() {
		const dialTimeout = 5 * time.Second
		s.publicClient = httpclient.NoRedirectClient(&http.Client{
			Transport: httpclient.PublicTransport(dialTimeout, false), Timeout: 15 * time.Second,
		})
		s.privateClient = httpclient.NoRedirectClient(&http.Client{
			Transport: httpclient.DirectTransport(dialTimeout), Timeout: 15 * time.Second,
		})
	})
	if s.allowsPrivate(ctx, owner) {
		return s.privateClient
	}
	return s.publicClient
}

func (s *Service) requestJSON(ctx context.Context, owner, method, endpoint, bearer string, body io.Reader, result any) error {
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
	resp, err := s.providerClient(ctx, owner).Do(req)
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

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/OXeu/shinona/internal/run"
)

const (
	scfReadyPath    = "/runtime/init/ready"
	scfNextPath     = "/runtime/invocation/next"
	scfResponsePath = "/runtime/invocation/response"
	scfErrorPath    = "/runtime/invocation/error"

	scfPollRetryDelay = 250 * time.Millisecond
	scfPostTimeout    = 5 * time.Second
	maxSCFEventLen    = 128 << 10

	// Leave room in the lease column for the per-claim token.
	maxLeaseIDLen = 128
)

type scfRuntimeClient struct {
	endpoint string
	client   *http.Client
}

type scfInvocation struct {
	payload []byte
	headers http.Header
}

func (c scfRuntimeClient) serve(ctx context.Context, logger *slog.Logger, runner run.StepRunner, budgetPinned bool) error {
	if err := c.post(ctx, scfReadyPath, " "); err != nil && ctx.Err() == nil {
		return err
	}
	for ctx.Err() == nil {
		invocation, err := c.next(ctx)
		if err != nil {
			if ctx.Err() == nil {
				logger.Warn("poll SCF runtime", "error", err)
			}
			if !waitSCFPollRetry(ctx) {
				break
			}
			continue
		}
		err = invocation.execute(ctx, runner, budgetPinned)
		if err := c.report(ctx, err); err != nil && ctx.Err() == nil {
			return err
		}
	}
	return nil
}

func waitSCFPollRetry(ctx context.Context) bool {
	timer := time.NewTimer(scfPollRetryDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (c scfRuntimeClient) next(ctx context.Context) (scfInvocation, error) {
	resp, err := c.request(ctx, http.MethodGet, scfNextPath, nil)
	if err != nil {
		return scfInvocation{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxSCFEventLen+1))
	if err != nil {
		return scfInvocation{}, fmt.Errorf("read SCF invocation: %w", err)
	}
	return scfInvocation{payload: raw, headers: resp.Header}, nil
}

func (c scfRuntimeClient) report(ctx context.Context, invocationErr error) error {
	if invocationErr == nil {
		return c.post(ctx, scfResponsePath, `{"ok":true}`)
	}
	payload, err := json.Marshal(struct {
		Message string `json:"errorMessage"`
		Type    string `json:"errorType"`
	}{Message: invocationErr.Error(), Type: "StepError"})
	if err != nil {
		return err
	}
	return c.post(ctx, scfErrorPath, string(payload))
}

func (c scfRuntimeClient) post(ctx context.Context, path string, body string) error {
	ctx, cancel := context.WithTimeout(ctx, scfPostTimeout)
	defer cancel()
	resp, err := c.request(ctx, http.MethodPost, path, strings.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxSCFEventLen))
	return nil
}

func (c scfRuntimeClient) request(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint+path, body)
	if err != nil {
		return nil, fmt.Errorf("create SCF runtime request for %s: %w", path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("SCF runtime %s: %w", path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxSCFEventLen))
		return nil, fmt.Errorf("SCF runtime %s returned HTTP %d", path, resp.StatusCode)
	}
	return resp, nil
}

func (inv scfInvocation) execute(ctx context.Context, runner run.StepRunner, budgetPinned bool) error {
	event, err := parseSCFStepEvent(inv.payload)
	if err != nil {
		return err
	}
	requestID := firstSCFHeader(inv.headers, "SCF-Request-Id", "Request_Id")
	if requestID != "" && len(requestID) <= maxLeaseIDLen {
		runner.LeaseOwner = requestID + ":"
	}
	if !budgetPinned {
		raw := firstSCFHeader(inv.headers, "SCF-Function-Time-Limit-In-Ms", "Time_Limit_In_Ms")
		runner.StepBudget = scfInvocationBudget(raw, runner.StepBudget)
	}
	if runner.StepBudget > 0 {
		stepCtx, cancel := context.WithTimeout(ctx, runner.StepBudget)
		defer cancel()
		ctx = stepCtx
	}
	if event.RunID != "" {
		return runner.ExecuteStep(ctx, event.RunID)
	}
	return runner.SweepAndDispatch(ctx, run.DefaultWorkerConcurrency)
}

func firstSCFHeader(headers http.Header, names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(headers.Get(name)); value != "" {
			return value
		}
	}
	return ""
}

func scfInvocationBudget(raw string, fallback time.Duration) time.Duration {
	milliseconds, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || milliseconds <= 0 || milliseconds > math.MaxInt64/int64(time.Millisecond) {
		return fallback
	}
	limit := time.Duration(milliseconds) * time.Millisecond
	budget := limit / 5 * 4
	if margin := limit - 45*time.Second; margin > 0 {
		budget = min(budget, margin)
	}
	return budget
}

func parseSCFStepEvent(payload []byte) (run.StepEvent, error) {
	var envelope *struct {
		run.StepEvent
		Type        string
		TriggerName string
		Action      string
	}
	if len(payload) > maxSCFEventLen || json.Unmarshal(payload, &envelope) != nil || envelope == nil {
		return run.StepEvent{}, errors.New("invalid SCF invocation event")
	}
	if strings.TrimSpace(envelope.RunID) != "" {
		return envelope.StepEvent, nil
	}
	if envelope.Type == "Timer" || strings.TrimSpace(envelope.TriggerName) != "" || envelope.Action == "sweep" {
		return run.StepEvent{}, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err == nil && len(fields) == 0 {
		return run.StepEvent{}, nil
	}
	return run.StepEvent{}, errors.New("SCF invocation requires a runId or a sweep event")
}

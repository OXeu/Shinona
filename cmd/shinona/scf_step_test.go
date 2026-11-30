package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/run"
)

type runtimeRoundTripper func(*http.Request) (*http.Response, error)

func (f runtimeRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type scfStepStore struct {
	run.StepStore
	claim func(ctx context.Context, runID, leaseOwner string, ttl time.Duration) error
	sweep func(ctx context.Context, limit int) error
}

func (s scfStepStore) ClaimStep(ctx context.Context, runID, owner string, _ time.Time, ttl time.Duration) (*run.Run, error) {
	return nil, s.claim(ctx, runID, owner, ttl)
}

func (s scfStepStore) SweepExpiredLeases(ctx context.Context, _ time.Time, limit int) ([]run.Run, error) {
	return nil, s.sweep(ctx, limit)
}

func (scfStepStore) ListEligibleRuns(context.Context, time.Time, int) ([]run.Run, error) {
	return []run.Run{{ID: "eligible"}}, nil
}

type scfTestDispatcher func(context.Context, run.StepEvent) error

func (f scfTestDispatcher) DispatchStep(ctx context.Context, event run.StepEvent) error {
	return f(ctx, event)
}

func TestSCFRuntimeInvocations(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var observed []string
	runtimeAPI := scfRuntimeClient{endpoint: "http://scf.internal", client: &http.Client{
		Transport: runtimeRoundTripper(func(req *http.Request) (*http.Response, error) {
			recorder := httptest.NewRecorder()
			event := serveSCFTestRuntime(t, recorder, req, &observed)
			if !event {
				cancel()
				return nil, req.Context().Err()
			}
			return recorder.Result(), nil
		}),
	}}
	steps := scfStepStore{
		claim: func(ctx context.Context, id, owner string, ttl time.Duration) error {
			observed = append(observed, "claim "+id)
			if ttl != 40*time.Second {
				t.Errorf("lease TTL = %s", ttl)
			}
			if id == "fails" {
				assertSCFDeadline(t, ctx, 240*time.Second)
				if !strings.HasPrefix(owner, "instance:") {
					t.Errorf("lease owner = %q, want instance prefix", owner)
				}
				return errors.New("could not claim step")
			}
			assertSCFDeadline(t, ctx, 75*time.Second)
			if !strings.HasPrefix(owner, "request-1:") {
				t.Errorf("lease owner = %q, want request ID prefix", owner)
			}
			return nil
		},
		sweep: func(ctx context.Context, limit int) error {
			assertSCFDeadline(t, ctx, 8*time.Second)
			if limit != run.DefaultWorkerConcurrency {
				t.Errorf("sweep limit = %d", limit)
			}
			observed = append(observed, "sweep")
			return nil
		},
	}
	runner := run.StepRunner{
		Stores: run.ServiceStores{Steps: steps}, LeaseTTL: 40 * time.Second, StepBudget: 240 * time.Second,
		LeaseOwner: "instance:", Dispatcher: scfTestDispatcher(func(_ context.Context, event run.StepEvent) error {
			observed = append(observed, "dispatch "+event.RunID)
			return nil
		}),
	}
	if err := runtimeAPI.serve(ctx, slog.New(slog.DiscardHandler), runner, false); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"ready", "claim run-1", "response", "sweep", "dispatch eligible", "response", "claim fails", "error", "error",
	}
	if !reflect.DeepEqual(observed, want) {
		t.Errorf("invocation sequence = %v, want %v", observed, want)
	}
}

func serveSCFTestRuntime(t *testing.T, w http.ResponseWriter, req *http.Request, observed *[]string) bool {
	t.Helper()
	path := req.URL.Path
	method := http.MethodPost
	if path == "/runtime/invocation/next" {
		method = http.MethodGet
	}
	if req.Method != method {
		t.Errorf("%s used %s, want %s", path, req.Method, method)
	}
	if path == "/runtime/invocation/next" {
		switch len(*observed) {
		case 1:
			w.Header().Set("SCF-Request-Id", "request-1")
			w.Header().Set("SCF-Function-Time-Limit-In-Ms", "120000")
			_, _ = io.WriteString(w, `{"runId":"run-1"}`)
		case 3:
			w.Header().Set("Time_Limit_In_Ms", "10000")
			_, _ = io.WriteString(w, `{"Type":"Timer","TriggerName":"step-sweep"}`)
		case 6:
			_, _ = io.WriteString(w, `{"runId":"fails"}`)
		case 8:
			_, _ = io.WriteString(w, `{"unknown":true}`)
		default:
			return false
		}
		return true
	}
	defer req.Body.Close()
	body, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatal(err)
	}
	var name, wantBody string
	switch path {
	case "/runtime/init/ready":
		name, wantBody = "ready", " "
	case "/runtime/invocation/response":
		name, wantBody = "response", `{"ok":true}`
	case "/runtime/invocation/error":
		name, wantBody = "error", `{"errorMessage":"could not claim step","errorType":"StepError"}`
		if len(*observed) == 8 {
			wantBody = `{"errorMessage":"SCF invocation requires a runId or a sweep event","errorType":"StepError"}`
		}
	default:
		t.Fatalf("unexpected runtime request %s", path)
	}
	if string(body) != wantBody {
		t.Errorf("%s body = %q, want %q", path, body, wantBody)
	}
	*observed = append(*observed, name)
	return true
}

func TestSCFInvocationBudgetOverride(t *testing.T) {
	store := scfStepStore{claim: func(ctx context.Context, _, _ string, _ time.Duration) error {
		assertSCFDeadline(t, ctx, 10*time.Second)
		return nil
	}}
	invocation := scfInvocation{payload: []byte(`{"runId":"run-1"}`), headers: make(http.Header)}
	invocation.headers.Set("SCF-Function-Time-Limit-In-Ms", "300000")
	runner := run.StepRunner{Stores: run.ServiceStores{Steps: store}, StepBudget: 10 * time.Second}
	if err := invocation.execute(t.Context(), runner, true); err != nil {
		t.Fatal(err)
	}
}

func assertSCFDeadline(t *testing.T, ctx context.Context, want time.Duration) {
	t.Helper()
	deadline, ok := ctx.Deadline()
	if left := time.Until(deadline); !ok || left > want || left < want-time.Second {
		t.Errorf("invocation deadline leaves %s, want %s", left, want)
	}
}

func TestSCFRuntimePollRetries(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	polls := 0
	runtimeAPI := scfRuntimeClient{endpoint: "http://scf.internal", client: &http.Client{
		Transport: runtimeRoundTripper(func(req *http.Request) (*http.Response, error) {
			recorder := httptest.NewRecorder()
			if req.Method == http.MethodGet {
				polls++
				if polls == 1 {
					return nil, errors.New("temporary transport failure")
				}
				cancel()
				return nil, req.Context().Err()
			}
			defer req.Body.Close()
			return recorder.Result(), nil
		}),
	}}
	start := time.Now()
	if err := runtimeAPI.serve(ctx, slog.New(slog.DiscardHandler), run.StepRunner{}, false); err != nil {
		t.Fatal(err)
	}
	if polls != 2 || time.Since(start) < scfPollRetryDelay {
		t.Errorf("runtime polled %d times in %s, want a delayed retry", polls, time.Since(start))
	}
}

func TestParseSCFStepEvent(t *testing.T) {
	for _, tc := range []struct {
		body    string
		runID   string
		wantErr bool
	}{
		{`{"runId":"run-1"}`, "run-1", false},
		{`{"Type":"Timer","TriggerName":"step-sweep","Time":"2019-01-01T00:00:00Z"}`, "", false},
		{`{"TriggerName":"step-sweep"}`, "", false},
		{`{"Action":"sweep"}`, "", false},
		{`{ }`, "", false},
		{`{"runId":""}`, "", true},
		{`{"runId":123}`, "", true},
		{`{"Type":"Unsupported"}`, "", true},
		{`null`, "", true},
		{`[]`, "", true},
		{`{}` + `{}`, "", true},
	} {
		t.Run(tc.body, func(t *testing.T) {
			event, err := parseSCFStepEvent([]byte(tc.body))
			if event.RunID != tc.runID || (err != nil) != tc.wantErr {
				t.Errorf("event = %+v, error = %v", event, err)
			}
		})
	}
}

func TestShinonaRolesAndStepSettings(t *testing.T) {
	for _, tc := range []struct {
		role   processRole
		budget time.Duration
	}{
		{roleAll, 0}, {roleAPI, 0}, {roleStep, 240 * time.Second},
	} {
		e := environment{"SHINONA_ROLE": string(tc.role)}
		role, err := configuredRole(e)
		if err != nil || role != tc.role {
			t.Fatalf("role = %q, want %q, error %v", role, tc.role, err)
		}
		steps, err := configuredSteps(e, role)
		if err != nil || steps.leaseTTL != 45*time.Second || steps.budget != tc.budget || steps.budgetPinned {
			t.Errorf("role %s settings = %+v, error %v", role, steps, err)
		}
	}
	steps, err := configuredSteps(environment{"SHINONA_STEP_LEASE_TTL": "30s", "SHINONA_STEP_BUDGET": "0"}, roleStep)
	if err != nil || steps.leaseTTL != 30*time.Second || steps.budget != 0 || !steps.budgetPinned {
		t.Errorf("overridden step settings = %+v, error %v", steps, err)
	}
	for _, invalid := range []environment{
		{"SHINONA_STEP_LEASE_TTL": "0"}, {"SHINONA_STEP_LEASE_TTL": "bad"}, {"SHINONA_STEP_BUDGET": "-1s"},
	} {
		if _, err := configuredSteps(invalid, roleStep); err == nil {
			t.Errorf("expected step settings error for %v", invalid)
		}
	}
	if _, err := configuredRole(environment{"SHINONA_ROLE": "unknown"}); err == nil || !strings.Contains(err.Error(), "SHINONA_ROLE") {
		t.Errorf("invalid role error = %v", err)
	}
}

func TestAPIRoleRequiresSCFConfig(t *testing.T) {
	t.Setenv("SHINONA_ROLE", "api")
	for _, key := range []string{
		"SHINONA_SCF_STEP_FUNCTION",
		"SHINONA_SCF_SECRET_ID", "TENCENTCLOUD_SECRETID", "TENCENTCLOUD_SECRET_ID", "TENCENT_SECRET_ID",
		"SHINONA_SCF_SECRET_KEY", "TENCENTCLOUD_SECRETKEY", "TENCENTCLOUD_SECRET_KEY", "TENCENT_SECRET_KEY",
	} {
		t.Setenv(key, "")
	}
	e := environment{"SHINONA_ADDR": "invalid address"}
	err := serve(t.Context(), slog.New(slog.DiscardHandler), e)
	for _, key := range []string{"SHINONA_SCF_STEP_FUNCTION", "SHINONA_SCF_SECRET_ID", "SHINONA_SCF_SECRET_KEY"} {
		if err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("API startup must reject missing %s before HTTP setup, got %v", key, err)
		}
	}
}

func TestStepRoleSelectsRuntimeOrPolling(t *testing.T) {
	t.Setenv("SHINONA_ROLE", "step")
	t.Setenv("SHINONA_SCF_STEP_FUNCTION", "")
	t.Setenv("SHINONA_AGENT_WORKERS", "invalid")
	t.Setenv("SCF_RUNTIME_API_PORT", "")
	logger := slog.New(slog.DiscardHandler)
	t.Setenv("SCF_RUNTIME_API", "localhost")
	if err := serve(t.Context(), logger, nil); err == nil || !strings.Contains(err.Error(), "SHINONA_SCF_STEP_FUNCTION") {
		t.Errorf("step role with runtime origin = %v, want missing SCF configuration", err)
	}
	t.Setenv("SCF_RUNTIME_API", "")
	if err := serve(t.Context(), logger, nil); err == nil || !strings.Contains(err.Error(), "SHINONA_AGENT_WORKERS") {
		t.Errorf("step role without runtime origin = %v, want invalid polling worker count", err)
	}
}

func TestSCFRuntimeOrigin(t *testing.T) {
	for _, tc := range []struct {
		address string
		port    string
		want    string
	}{
		{"127.0.0.1", "9001", "http://127.0.0.1:9001"},
		{"scf.internal", "", "http://scf.internal"},
		{"127.0.0.1:8000", "9001", "http://127.0.0.1:8000"},
		{"http://[::1]", "9001", "http://[::1]:9001"},
		{"::1", "", "http://[::1]"},
		{"http://scf.internal/", "", "http://scf.internal"},
		{"", "", ""},
		{"scf.internal/path", "", ""},
		{"https://scf.internal", "", ""},
		{"scf.internal", "bogus", ""},
	} {
		t.Run(tc.address+" "+tc.port, func(t *testing.T) {
			t.Setenv("SCF_RUNTIME_API", tc.address)
			t.Setenv("SCF_RUNTIME_API_PORT", tc.port)
			origin, err := scfRuntimeOrigin(nil)
			if origin != tc.want || (err != nil) != (tc.want == "") {
				t.Errorf("origin = %q, error = %v, want %q", origin, err, tc.want)
			}
		})
	}
}

func TestSCFStepCommand(t *testing.T) {
	t.Setenv("SCF_RUNTIME_API", "")
	logger := slog.New(slog.DiscardHandler)
	if err := runCommand(t.Context(), logger, nil, []string{"scf-step"}, io.Discard); err == nil ||
		!strings.Contains(err.Error(), "SCF_RUNTIME_API") {
		t.Errorf("scf-step without runtime origin returned %v", err)
	}
	if err := validateCommand([]string{"scf-step", "extra"}); err == nil {
		t.Error("scf-step accepted an extra argument")
	}
}

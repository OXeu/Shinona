package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/klauspost/compress/zstd"

	"github.com/OXeu/shinona/internal/adapter/demo"
	"github.com/OXeu/shinona/internal/adapter/e2b"
	"github.com/OXeu/shinona/internal/adapter/rest"
	"github.com/OXeu/shinona/internal/adapter/sqlstore"
	"github.com/OXeu/shinona/internal/adapter/sshsandbox"
	"github.com/OXeu/shinona/internal/adapter/terminal"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
)

// Poll in-memory peek results closely at first, then back off to limit HTTP
// traffic and allocations during longer operations.
var benchmarkSandboxPeekDelays = [...]time.Duration{
	2 * time.Millisecond,
	4 * time.Millisecond,
	6 * time.Millisecond,
	8 * time.Millisecond,
	10 * time.Millisecond,
	15 * time.Millisecond,
	20 * time.Millisecond,
	30 * time.Millisecond,
	50 * time.Millisecond,
}

type benchmarkSandboxProvider struct {
	name string
	open func(*testing.B, *sqlstore.Database) sandbox.ManagedProjectProvider
}

func BenchmarkSandboxAPI(b *testing.B) {
	for _, backend := range []benchmarkSandboxProvider{
		{name: "ssh", open: benchmarkSSHProvider},
		{name: "e2b", open: benchmarkE2BProvider},
	} {
		b.Run(backend.name, func(b *testing.B) {
			for _, operation := range []struct {
				name string
				run  func(*testing.B, *benchmarkSandbox)
			}{
				{"GitChanges", benchmarkGitChanges},
				{"FileList", benchmarkFileList},
				{"WorkspacePreview", benchmarkWorkspacePreview},
				{"WorkspaceCommit", benchmarkWorkspaceCommit},
				{"GitHistory", benchmarkGitHistory},
				{"Initialize", benchmarkSandboxInitialize},
				{"Recreate", benchmarkSandboxRecreate},
				{"Destroy", benchmarkSandboxDestroy},
				{"PTYRoundTrip", benchmarkPTY},
				{"TerminalCreate", benchmarkTerminalCreate},
			} {
				b.Run(operation.name, func(b *testing.B) {
					repo := benchmarkRepository(b)
					provider := backend.open(b, repo)
					operation.run(b, newBenchmarkSandbox(b, repo, backend.name, provider))
				})
			}
		})
	}
}

func benchmarkSSHProvider(b *testing.B, _ *sqlstore.Database) sandbox.ManagedProjectProvider {
	b.Helper()
	address := os.Getenv("SHINONA_BENCH_SSH_ADDRESS")
	if address == "" {
		b.Skip("set SHINONA_BENCH_SSH_ADDRESS to use a disposable SSH/Docker benchmark host")
	}
	provider, err := sshsandbox.New(sshsandbox.Config{
		Address:         address,
		User:            os.Getenv("SHINONA_BENCH_SSH_USER"),
		KeyPath:         os.Getenv("SHINONA_BENCH_SSH_KEY_PATH"),
		HostFingerprint: os.Getenv("SHINONA_BENCH_SSH_HOST_FINGERPRINT"),
		Template:        os.Getenv("SHINONA_BENCH_SSH_IMAGE"),
	})
	if err != nil {
		b.Fatal(err)
	}
	return provider
}

func benchmarkE2BProvider(b *testing.B, repo *sqlstore.Database) sandbox.ManagedProjectProvider {
	b.Helper()
	key := os.Getenv("SHINONA_BENCH_E2B_API_KEY")
	if key == "" {
		b.Skip("set SHINONA_BENCH_E2B_API_KEY to use a dedicated E2B benchmark account")
	}
	template := os.Getenv("SHINONA_BENCH_E2B_TEMPLATE")
	if template == "" {
		b.Fatal("set SHINONA_BENCH_E2B_TEMPLATE to a benchmark template with sh and git")
	}
	provider, err := e2b.New(e2b.Config{
		APIKey: key, Template: template, Timeout: 5 * time.Minute, OnTimeout: sandbox.TimeoutKill,
		BaseURL:  os.Getenv("SHINONA_BENCH_E2B_API_URL"),
		ProxyURL: os.Getenv("SHINONA_BENCH_E2B_PROXY_URL"),
		Domain:   os.Getenv("SHINONA_BENCH_E2B_DOMAIN"),
	}, nil, repo.E2B)
	if err != nil {
		b.Fatal(err)
	}
	return provider
}

type benchmarkSandbox struct {
	*benchmarkAPI
	provider sandbox.ManagedProjectProvider
	spec     sandbox.Spec
}

func newBenchmarkSandbox(b *testing.B, repo *sqlstore.Database, name string, provider sandbox.ManagedProjectProvider) *benchmarkSandbox {
	b.Helper()
	api := newBenchmarkAPI(b, repo, benchmarkTarget(name, provider, demo.Agent{}), uuid.NewString, nil)
	project, err := api.service.CreateProject(b.Context(), api.owner, "Sandbox benchmark")
	if err != nil {
		b.Fatal(err)
	}
	sandboxConfig := run.ProjectSandboxConfig{Provider: name}
	if err := repo.Projects.SaveProjectSandboxConfig(b.Context(), api.owner, project.ID, sandboxConfig); err != nil {
		b.Fatal(err)
	}
	spec := sandbox.Spec{OwnerID: api.owner, ProjectID: project.ID, Policy: sandbox.Shared}
	b.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(b.Context()), 30*time.Second)
		defer cancel()
		if err := provider.DestroyProject(ctx, spec, nil); err != nil {
			b.Errorf("clean up benchmark sandbox for project %s: %v", spec.ProjectID, err)
		}
	})
	return &benchmarkSandbox{api, provider, spec}
}

func (s *benchmarkSandbox) sandboxREST(b *testing.B, method, path string, body []byte, want int, result any) benchmarkResponse {
	b.Helper()
	ctx, cancel := context.WithTimeout(b.Context(), run.DefaultWorkspaceTimeouts().Lifecycle+5*time.Second)
	defer cancel()
	response, err := s.measuredRequest(ctx, s.Client(), method, path, body, http.StatusAccepted, nil)
	if err != nil {
		b.Fatal(err)
	}
	pollPath := rest.Prefix + sandboxPeekTestPath(b, response.body)
	attempt := 0
	for {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, s.URL+pollPath, nil)
		if err != nil {
			b.Fatal(err)
		}
		request.Header.Set("Accept-Encoding", "zstd")
		poll, err := s.Client().Do(request)
		if err != nil {
			b.Fatal(err)
		}
		data, err := io.ReadAll(poll.Body)
		_ = poll.Body.Close()
		if err != nil {
			b.Fatal(err)
		}
		wireBytes := len(data)
		if poll.Header.Get("Content-Encoding") == "zstd" {
			decoder := benchmarkZstdDecoders.Get().(*zstd.Decoder)
			data, err = decoder.DecodeAll(data, nil)
			benchmarkZstdDecoders.Put(decoder)
			if err != nil {
				b.Fatal(err)
			}
		}
		if poll.StatusCode == http.StatusAccepted {
			if rest.Prefix+sandboxPeekTestPath(b, data) != pollPath {
				b.Fatalf("peek ID changed: %s", data)
			}
			delay := benchmarkSandboxPeekDelays[min(attempt, len(benchmarkSandboxPeekDelays)-1)]
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				b.Fatal(ctx.Err())
			}
			attempt++
			continue
		}
		if poll.StatusCode != want {
			b.Fatalf("%s peek returned %d, want %d: %s", path, poll.StatusCode, want, data)
		}
		if result != nil {
			if err := json.Unmarshal(data, result); err != nil {
				b.Fatalf("decode %s: %v", path, err)
			}
		}
		return benchmarkResponse{body: data, header: poll.Header, trailer: poll.Trailer, wireBytes: wireBytes}
	}
}

func (s *benchmarkSandbox) lifecycle(b *testing.B, method, suffix string) func() {
	b.Helper()
	path := rest.Prefix + "/projects/" + url.PathEscape(s.spec.ProjectID) + "/sandbox" + suffix
	return func() {
		b.Helper()
		s.sandboxREST(b, method, path, nil, http.StatusNoContent, nil)
	}
}

func (s *benchmarkSandbox) requireState(b *testing.B, want sandbox.ProjectState) sandbox.ProjectStatus {
	b.Helper()
	ctx, cancel := context.WithTimeout(b.Context(), 15*time.Second)
	defer cancel()
	status, err := s.provider.ProjectStatus(ctx, s.spec)
	if err != nil || status.State != want {
		b.Fatalf("sandbox state = %+v, want %s: %v", status, want, err)
	}
	return status
}

func benchmarkSandboxInitialize(b *testing.B, s *benchmarkSandbox) {
	create, destroy := s.lifecycle(b, http.MethodPost, ""), s.lifecycle(b, http.MethodDelete, "")
	s.requireState(b, sandbox.ProjectNone)
	for b.Loop() {
		create()
		b.StopTimer()
		s.requireState(b, sandbox.ProjectRunning)
		destroy()
		s.requireState(b, sandbox.ProjectNone)
		b.StartTimer()
	}
}

func benchmarkSandboxRecreate(b *testing.B, s *benchmarkSandbox) {
	s.lifecycle(b, http.MethodPost, "")()
	previous := s.requireState(b, sandbox.ProjectRunning)
	recreate := s.lifecycle(b, http.MethodPost, "/recreate")
	for b.Loop() {
		recreate()
		b.StopTimer()
		current := s.requireState(b, sandbox.ProjectRunning)
		if current.ID == "" || current.ID == previous.ID {
			b.Fatalf("recreate preserved the previous sandbox ID: %q", current.ID)
		}
		previous = current
		b.StartTimer()
	}
}

func benchmarkSandboxDestroy(b *testing.B, s *benchmarkSandbox) {
	create, destroy := s.lifecycle(b, http.MethodPost, ""), s.lifecycle(b, http.MethodDelete, "")
	for b.Loop() {
		b.StopTimer()
		create()
		s.requireState(b, sandbox.ProjectRunning)
		b.StartTimer()

		destroy()
		b.StopTimer()
		s.requireState(b, sandbox.ProjectNone)
		b.StartTimer()
	}
}

func (s *benchmarkSandbox) execProject(b *testing.B, script string) string {
	b.Helper()
	ctx, cancel := context.WithTimeout(b.Context(), 45*time.Second)
	defer cancel()
	ws, err := s.provider.OpenProject(ctx, s.spec)
	if err != nil {
		b.Fatal(err)
	}
	defer func() {
		if err := ws.Close(ctx); err != nil {
			b.Error(err)
		}
	}()
	result, err := ws.Exec(ctx, sandbox.Command{Program: "sh", Args: []string{"-ec", script}})
	if err != nil || result.ExitCode != 0 {
		b.Fatalf("run sandbox fixture command: %+v, %v", result, err)
	}
	return result.Stdout
}

func (s *benchmarkSandbox) gitFixture(b *testing.B) string {
	b.Helper()
	s.lifecycle(b, http.MethodPost, "")()
	session := s.session(b, s.spec.ProjectID)
	s.execProject(b, `
		mkdir benchmark-repo
		cd benchmark-repo
		git init -q -b main --template=
		git config user.name Benchmark
		git config user.email benchmark@example.invalid
		mkdir src
		i=1
		while [ "$i" -le 40 ]; do
			printf 'fixture %s\n' "$i" > "src/file-$i.txt"
			i=$((i+1))
		done
		i=1
		while [ "$i" -le 1024 ]; do
			printf 'preview fixture %04d\n' "$i"
			i=$((i+1))
		done > src/file-2.txt
		git add src
		git commit -qm 'Fixture tree'
		i=1
		while [ "$i" -le 11 ]; do
			printf 'version %s\n' "$i" > src/file-1.txt
			git commit -qam "Fixture version $i"
			i=$((i+1))
		done
		printf 'modified\n' >> src/file-1.txt
		printf 'untracked\n' > src/local.txt
	`)
	if err := s.repo.Projects.SetWorkspaceRoot(b.Context(), s.owner, session, s.spec.ProjectID, "benchmark-repo"); err != nil {
		b.Fatal(err)
	}
	return session
}

func benchmarkGitChanges(b *testing.B, s *benchmarkSandbox) {
	session := s.gitFixture(b)
	path := benchmarkSessionPath(session) + "/workspace/changes"
	var result struct {
		Branch    string
		Truncated bool
		Entries   []struct {
			Path, Status string
			Untracked    bool
		}
	}
	var size benchmarkPayloadSize
	for b.Loop() {
		size.add(s.sandboxREST(b, http.MethodGet, path, nil, http.StatusOK, &result))
		if result.Branch != "main" || result.Truncated || len(result.Entries) != 2 ||
			result.Entries[0].Path != "src/file-1.txt" || result.Entries[1].Path != "src/local.txt" || !result.Entries[1].Untracked {
			b.Fatalf("unexpected git changes: %+v", result)
		}
	}
	size.report(b)
}

func benchmarkFileList(b *testing.B, s *benchmarkSandbox) {
	session := s.gitFixture(b)
	path := benchmarkSessionPath(session) + "/workspace/files?path=benchmark-repo%2Fsrc"
	var result struct {
		Truncated bool
		Entries   []struct {
			Path, Name string
			Directory  bool
		}
	}
	var size benchmarkPayloadSize
	for b.Loop() {
		size.add(s.sandboxREST(b, http.MethodGet, path, nil, http.StatusOK, &result))
		if result.Truncated || len(result.Entries) != 41 {
			b.Fatalf("unexpected directory listing: %+v", result)
		}
	}
	size.report(b)
}

func benchmarkGitHistory(b *testing.B, s *benchmarkSandbox) {
	session := s.gitFixture(b)
	path := benchmarkSessionPath(session) + "/workspace/history"
	var result struct {
		Truncated bool
		Entries   []struct {
			Hash, Short, Author, Date, Subject string
		}
	}
	var size benchmarkPayloadSize
	for b.Loop() {
		size.add(s.sandboxREST(b, http.MethodGet, path, nil, http.StatusOK, &result))
		if result.Truncated || len(result.Entries) != 12 || result.Entries[0].Subject != "Fixture version 11" {
			b.Fatalf("unexpected git history: %+v", result)
		}
	}
	size.report(b)
}

func benchmarkWorkspacePreview(b *testing.B, s *benchmarkSandbox) {
	session := s.gitFixture(b)
	path := benchmarkSessionPath(session) + "/workspace/preview?path=benchmark-repo%2Fsrc%2Ffile-2.txt"
	var result struct {
		Text      string
		Truncated bool
	}
	var size benchmarkPayloadSize
	for b.Loop() {
		size.add(s.sandboxREST(b, http.MethodGet, path, nil, http.StatusOK, &result))
		if !result.Truncated || len(result.Text) != 16<<10 || !strings.HasPrefix(result.Text, "preview fixture 0001\n") {
			b.Fatalf("unexpected preview: %d bytes, truncated=%t", len(result.Text), result.Truncated)
		}
	}
	size.report(b)
}

func benchmarkWorkspaceCommit(b *testing.B, s *benchmarkSandbox) {
	session := s.gitFixture(b)
	path := benchmarkSessionPath(session) + "/workspace/commits"
	const message = "Benchmark workspace changes"
	var changes struct{ Selection map[string]string }
	s.sandboxREST(b, http.MethodGet, benchmarkSessionPath(session)+"/workspace/changes", nil, http.StatusOK, &changes)
	request := s.requestBody(b, map[string]any{"message": message, "paths": []string{"src/file-1.txt"}, "selection": changes.Selection})
	var size benchmarkPayloadSize
	for b.Loop() {
		var hash string
		size.add(s.sandboxREST(b, http.MethodPost, path, request, http.StatusCreated, &hash))
		b.StopTimer()
		if _, err := strconv.ParseUint(hash, 16, 64); len(hash) < 7 || err != nil {
			b.Fatalf("invalid short commit hash %q", hash)
		}
		output := s.execProject(b, "git -C benchmark-repo log -1 --format='%h %s' && git -C benchmark-repo reset --mixed HEAD^")
		if !strings.HasPrefix(output, hash+" "+message+"\n") {
			b.Fatalf("commit was not written: %q", output)
		}
		b.StartTimer()
	}
	size.report(b)
}

type benchmarkTerminalPoll struct {
	State     run.TerminalState `json:"state"`
	Offset    uint64            `json:"offset"`
	Data      string            `json:"data"`
	More      bool              `json:"more"`
	Truncated bool              `json:"truncated"`
}

const benchmarkTerminalPollInterval = 20 * time.Millisecond

func (s *benchmarkSandbox) readTerminalPoll(
	ctx context.Context, b *testing.B, method, path string, body []byte,
) benchmarkTerminalPoll {
	b.Helper()
	response, err := s.measuredRequest(ctx, s.Client(), method, path, body, http.StatusOK, nil)
	if err != nil {
		b.Fatal(err)
	}
	var result benchmarkTerminalPoll
	if err := json.Unmarshal(response.body, &result); err != nil {
		b.Fatalf("decode %s: %v", path, err)
	}
	return result
}

func (s *benchmarkSandbox) pollBenchmarkTerminal(
	ctx context.Context, b *testing.B, session, id string, offset uint64,
) benchmarkTerminalPoll {
	b.Helper()
	query := url.Values{"session": {session}, "terminal": {id}, "offset": {strconv.FormatUint(offset, 10)}}
	return s.readTerminalPoll(ctx, b, http.MethodGet, terminal.Path+"/poll?"+query.Encode(), nil)
}

func (s *benchmarkSandbox) openBenchmarkTerminal(b *testing.B, session string) (string, uint64) {
	b.Helper()
	request := s.requestBody(b, map[string]string{"session": session})
	response := s.post(b, terminal.Path+"/create", request, http.StatusCreated)
	var tab run.TerminalTab
	if err := json.Unmarshal(response.body, &tab); err != nil || tab.ID == "" || tab.Number < 1 {
		b.Fatalf("invalid terminal tab: %s, %v", response.body, err)
	}
	ctx, cancel := context.WithTimeout(b.Context(), 30*time.Second)
	defer cancel()
	var offset uint64
	for {
		result := s.pollBenchmarkTerminal(ctx, b, session, tab.ID, offset)
		offset = result.Offset
		if result.State != run.TerminalStarting && result.State != run.TerminalRunning {
			b.Fatalf("terminal failed before opening: %s", result.State)
		}
		if !result.More {
			if result.State == run.TerminalRunning {
				return tab.ID, offset
			}
			time.Sleep(benchmarkTerminalPollInterval)
		}
	}
}

func benchmarkTerminalCreate(b *testing.B, s *benchmarkSandbox) {
	s.lifecycle(b, http.MethodPost, "")()
	session := s.session(b, s.spec.ProjectID)
	var total time.Duration
	for b.Loop() {
		start := time.Now()
		id, _ := s.openBenchmarkTerminal(b, session)
		total += time.Since(start)
		b.StopTimer()
		request := s.requestBody(b, map[string]string{"session": session, "terminal": id})
		s.rest(b, http.MethodPost, terminal.Path+"/close", request, http.StatusNoContent, nil)
		b.StartTimer()
	}
	b.ReportMetric(float64(total)/float64(b.N)/float64(time.Microsecond), "ttfb-us/op")
}

func benchmarkPTY(b *testing.B, s *benchmarkSandbox) {
	s.lifecycle(b, http.MethodPost, "")()
	session := s.session(b, s.spec.ProjectID)
	id, offset := s.openBenchmarkTerminal(b, session)
	// The two arguments become adjacent only when the shell prints them, so
	// input echo cannot be mistaken for the actual PTY response.
	const marker = "shinona-benchmark-ready"
	roundTrip := func(command string) {
		ctx, cancel := context.WithTimeout(b.Context(), 15*time.Second)
		defer cancel()
		body := s.requestBody(b, map[string]any{
			"session":  session,
			"terminal": id,
			"data":     base64.StdEncoding.EncodeToString([]byte(command)),
			"offset":   offset,
		})
		result := s.readTerminalPoll(ctx, b, http.MethodPost, terminal.Path+"/input", body)
		var tail []byte
		for {
			offset = result.Offset
			if result.State == run.TerminalExited || result.State == run.TerminalFailed {
				b.Fatalf("terminal changed state during round trip: %s", result.State)
			}
			if result.Truncated {
				tail = tail[:0]
			}
			payload, err := base64.StdEncoding.DecodeString(result.Data)
			if err != nil {
				b.Fatal(err)
			}
			tail = append(tail, payload...)
			if bytes.Contains(tail, []byte(marker)) {
				return
			}
			// The output marker may cross HTTP response boundaries.
			tail = tail[max(0, len(tail)-len(marker)+1):]
			if !result.More {
				time.Sleep(benchmarkTerminalPollInterval)
			}
			result = s.pollBenchmarkTerminal(ctx, b, session, id, offset)
		}
	}
	command := "printf '%s%s\\n' 'shinona-benchmark-' 'ready'\r"
	roundTrip("stty -echo; " + command)
	for b.Loop() {
		roundTrip(command)
	}
}

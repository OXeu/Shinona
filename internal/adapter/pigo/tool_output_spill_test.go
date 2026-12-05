package pigo

import (
	"compress/gzip"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/OXeu/shinona/internal/sandbox"
)

func (w *outputWorkspace) finishGzipOutput(staging, temporary, final string) sandbox.Result {
	w.t.Helper()
	data, exists := w.files[staging]
	if !exists || staging != final+".gz.tmp" || temporary != final+".tmp" {
		w.t.Fatal("gzip spill did not use the expected staging paths")
	}
	if w.gzipFail {
		// Simulate a decompressor that writes data but fails on the truncated trailer.
		data = data[:len(data)-1]
	}
	w.files[temporary] = ""
	reader, err := gzip.NewReader(strings.NewReader(data))
	if err == nil {
		var decoded []byte
		decoded, err = io.ReadAll(reader)
		w.files[temporary] = string(decoded)
		closeErr := reader.Close()
		if err == nil {
			err = closeErr
		}
	}
	defer delete(w.files, staging)
	defer delete(w.files, temporary)
	if err != nil {
		return sandbox.Result{ExitCode: 1}
	}
	w.files[final] = w.files[temporary]
	return sandbox.Result{}
}

func TestToolOutputLargeJSONUsesGzip(t *testing.T) {
	var json strings.Builder
	json.WriteByte('[')
	random := rand.New(rand.NewPCG(1, 2))
	for i := range 12000 {
		if i > 0 {
			json.WriteByte(',')
		}
		fmt.Fprintf(&json, `{"id":%d,"value":"%016x","message":"%s"}`,
			i, random.Uint64(), strings.Repeat("compressible output ", 4))
	}
	json.WriteByte(']')
	full := json.String()
	const limit = 1024
	workspace := &outputWorkspace{t: t}
	output := overflowToolText(t.Context(), workspace, full, limit)
	assertSpilledOutput(t, workspace, output, full[:limit], full)
	rawChunks := (len(full) + toolOutputChunkBytes - 1) / toolOutputChunkBytes
	if len(full) <= 1<<20 || workspace.chunks < 2 || workspace.chunks*4 >= rawChunks || workspace.calls != workspace.chunks+2 {
		t.Fatalf("gzip did not substantially reduce transfer: bytes=%d raw chunks=%d gzip chunks=%d calls=%d",
			len(full), rawChunks, workspace.chunks, workspace.calls)
	}
	if workspace.scripts[0] != startGzipToolOutputScript || workspace.scripts[workspace.calls-1] != finishGzipToolOutputScript {
		t.Fatal("large JSON did not use the gzip transfer")
	}
	if len(workspace.files) != 1 {
		t.Fatal("gzip transfer left staging files behind")
	}
	t.Logf("%d bytes: %d raw chunks (%d calls) reduced to %d gzip chunks (%d calls)",
		len(full), rawChunks, rawChunks+2, workspace.chunks, workspace.calls)
}

func TestToolOutputGzipFallback(t *testing.T) {
	full := strings.Repeat("report line 界\n", 10000)
	const limit = 1024
	rawChunks := (len(full) + toolOutputChunkBytes - 1) / toolOutputChunkBytes
	for _, tc := range []struct {
		name      string
		workspace outputWorkspace
		attempt   []string
		chunks    int
	}{
		{"gzip unavailable", outputWorkspace{noGzip: true}, []string{startGzipToolOutputScript}, 0},
		{"decompression failure", outputWorkspace{gzipFail: true},
			[]string{startGzipToolOutputScript, appendToolOutputScript, finishGzipToolOutputScript}, 1},
		{"append failure", outputWorkspace{gzipAppendFail: true},
			[]string{startGzipToolOutputScript, appendToolOutputScript, cleanupGzipToolOutputScript}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspace := &tc.workspace
			workspace.t = t
			output := overflowToolText(t.Context(), workspace, full, limit)
			assertSpilledOutput(t, workspace, output, outputPrefix(full, limit), full)
			wantScripts := append(slices.Clone(tc.attempt), startToolOutputScript)
			for range rawChunks {
				wantScripts = append(wantScripts, appendToolOutputScript)
			}
			wantScripts = append(wantScripts, finishToolOutputScript)
			if !slices.Equal(workspace.scripts, wantScripts) || workspace.chunks != rawChunks+tc.chunks || len(workspace.files) != 1 {
				t.Fatalf("unexpected fallback: calls=%d chunks=%d files=%d", workspace.calls, workspace.chunks, len(workspace.files))
			}
		})
	}
}

func TestToolOutputSkipsGzipWithoutChunkSavings(t *testing.T) {
	// Random bytes encoded as printable text compress somewhat, but not enough to save a chunk.
	random := rand.NewChaCha8([32]byte{1})
	data := make([]byte, toolOutputChunkBytes*3/2)
	_, _ = random.Read(data)
	for _, tc := range []struct {
		name, full string
		chunks     int
	}{
		{"single chunk", strings.Repeat("x", toolOutputChunkBytes), 1},
		{"no chunk savings", base64.StdEncoding.EncodeToString(data), 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspace := &outputWorkspace{t: t}
			const limit = 1024
			output := overflowToolText(t.Context(), workspace, tc.full, limit)
			assertSpilledOutput(t, workspace, output, tc.full[:limit], tc.full)
			if workspace.calls != tc.chunks+2 || workspace.chunks != tc.chunks || len(workspace.files) != 1 ||
				workspace.scripts[0] != startToolOutputScript || workspace.scripts[workspace.calls-1] != finishToolOutputScript {
				t.Fatal("transfer did not go directly to raw chunks")
			}
		})
	}
}

func TestToolOutputGzipAbortDoesNotRetry(t *testing.T) {
	full := strings.Repeat("report line 界\n", 10000)
	const limit = 1024
	for _, tc := range []struct {
		name     string
		failAt   int
		cancelAt int
	}{
		{"start transport error", 1, 0},
		{"append transport error", 2, 0},
		{"finish transport error", 3, 0},
		{"canceled during append", 0, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			workspace := &outputWorkspace{t: t, failAt: tc.failAt, cancelAt: tc.cancelAt, cancel: cancel}
			output := overflowToolText(ctx, workspace, full, limit)
			if !strings.HasPrefix(output, outputPrefix(full, limit)+outputNotice) || !strings.Contains(output, "Could not save") {
				t.Fatal("aborted gzip spill lost the prefix or failure notice")
			}
			if workspace.calls != max(tc.failAt, tc.cancelAt) || workspace.scripts[0] != startGzipToolOutputScript {
				t.Fatalf("aborted gzip spill made %d calls", workspace.calls)
			}
		})
	}
}

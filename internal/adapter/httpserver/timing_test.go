package httpserver

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/timing"
)

func TestServerTimingHTTP(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ok", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add(timingHeader, "db;dur=0.1")
		timing.Start(r.Context(), "business_lookup")()
		_, _ = io.WriteString(w, "ok")
	})
	mux.HandleFunc("GET /empty", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("GET /redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/ok", http.StatusSeeOther)
	})
	handler := ServerTiming(mux)
	for _, test := range []struct {
		method, path string
		status       int
	}{
		{http.MethodGet, "/ok", http.StatusOK},
		{http.MethodGet, "/empty", http.StatusOK},
		{http.MethodGet, "/redirect", http.StatusSeeOther},
		{http.MethodGet, "/missing", http.StatusNotFound},
		{http.MethodPost, "/ok", http.StatusMethodNotAllowed},
	} {
		t.Run(test.method+" "+test.path, func(t *testing.T) {
			writer := httptest.NewRecorder()
			handler.ServeHTTP(writer, httptest.NewRequest(test.method, test.path, nil))
			response := writer.Result()
			defer response.Body.Close()
			if response.StatusCode != test.status {
				t.Fatalf("status = %d, want %d", response.StatusCode, test.status)
			}
			assertAppTiming(t, response.Header)
			if test.path == "/ok" && test.status == http.StatusOK && response.Header.Get(timingHeader) != "db;dur=0.1" {
				t.Fatal("existing timing metric was lost")
			}
			if test.path == "/ok" && test.status == http.StatusOK {
				assertTiming(t, response.Header, "business_lookup")
			}
		})
	}
}

func TestServerTimingCallCounts(t *testing.T) {
	handler := ServerTiming(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for range 2 {
			timing.Start(r.Context(), "mysql")()
		}
		timing.Start(r.Context(), "mysql_enqueue")()
		w.WriteHeader(http.StatusAccepted)
	}))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/", nil))
	assertTiming(t, response.Header(), "mysql")
	assertTiming(t, response.Header(), "mysql_enqueue")
	for _, value := range response.Header().Values(timingHeader) {
		if strings.HasPrefix(value, "mysql;") && !strings.HasSuffix(value, `;desc="calls=2"`) {
			t.Errorf("missing call count in %q", value)
		}
		if strings.HasPrefix(value, "mysql_enqueue;") {
			_, decimals, ok := strings.Cut(value, ".")
			if strings.Count(value, ";") != 1 || !ok || len(decimals) != 3 {
				t.Errorf("single-call metric does not use name;dur=X.XXX: %q", value)
			}
		}
	}
}

func TestServerTimingFlush(t *testing.T) {
	finish := make(chan struct{})
	server := httptest.NewServer(ServerTiming(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("timed writer must support HTTP flushing")
			return
		}
		flusher.Flush()
		<-finish
	})))
	defer server.Close()
	defer close(finish)
	client := server.Client()
	client.Timeout = 5 * time.Second
	response, err := client.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	assertAppTiming(t, response.Header)
}

func TestServerTimingTrailers(t *testing.T) {
	server := httptest.NewServer(ServerTiming(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		timing.Start(r.Context(), "transcript_load")()
		ctx, finish := StreamTiming(w, r.Context())
		defer finish()
		if err := http.NewResponseController(w).Flush(); err != nil {
			return
		}
		timing.Start(ctx, "protobuf_encode")()
		_, _ = io.WriteString(w, "frame")
	})))
	defer server.Close()
	response, err := server.Client().Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	assertTiming(t, response.Header, "transcript_load")
	data, err := io.ReadAll(response.Body)
	if err != nil || string(data) != "frame" {
		t.Fatalf("body = %q, err = %v", data, err)
	}
	assertTiming(t, response.Trailer, "protobuf_encode")
	if len(response.Trailer.Values(timingHeader)) != 1 {
		t.Fatalf("trailer repeated a header phase: %v", response.Trailer.Values(timingHeader))
	}
}

func TestServerTimingRetainsOversizedRequestHandling(t *testing.T) {
	router := gin.New()
	router.POST("/", Compress, func(c *gin.Context) {
		var payload struct{ Name string }
		err := DecodeJSON(c.Writer, c.Request, 16, &payload)
		if _, oversized := errors.AsType[*http.MaxBytesError](err); !oversized {
			t.Errorf("expected an oversized body, got %v", err)
			c.Status(http.StatusBadRequest)
			return
		}
		c.Status(http.StatusRequestEntityTooLarge)
	})
	server := httptest.NewServer(ServerTiming(router))
	defer server.Close()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL, strings.NewReader(`{"name":"too large"}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Accept-Encoding", ZstdEncoding)
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusRequestEntityTooLarge || !response.Close {
		t.Fatalf("status = %d, connection close = %t", response.StatusCode, response.Close)
	}
	assertAppTiming(t, response.Header)
}

func TestGinRoutesFlushErrorThroughServerTiming(t *testing.T) {
	wantErr := errors.New("broken pipe")
	gin.SetMode(gin.TestMode)
	router := gin.New()
	var gotErr error
	GinRoutes{IRoutes: router}.Handle("GET /stream", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		gotErr = http.NewResponseController(w).Flush()
	}))

	recorder := &failingFlushWriter{header: make(http.Header), err: wantErr}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	ServerTiming(router).ServeHTTP(recorder, request)
	if !errors.Is(gotErr, wantErr) {
		t.Fatalf("Flush() error = %v, want %v", gotErr, wantErr)
	}
	if recorder.status != http.StatusOK {
		t.Fatalf("status = %d, want 200", recorder.status)
	}
	assertAppTiming(t, recorder.header)
}

type failingFlushWriter struct {
	header http.Header
	status int
	err    error
}

func (w *failingFlushWriter) Header() http.Header { return w.header }

func (w *failingFlushWriter) WriteHeader(status int) { w.status = status }

func (*failingFlushWriter) Write(data []byte) (int, error) { return len(data), nil }

func (w *failingFlushWriter) FlushError() error { return w.err }

func assertAppTiming(t *testing.T, header http.Header) {
	t.Helper()
	assertTiming(t, header, "app")
}

func assertTiming(t *testing.T, header http.Header, name string) {
	t.Helper()
	var found int
	for _, value := range header.Values(timingHeader) {
		duration, ok := strings.CutPrefix(value, name+";dur=")
		if !ok {
			continue
		}
		duration, _, _ = strings.Cut(duration, ";")
		if milliseconds, err := strconv.ParseFloat(duration, 64); err != nil || milliseconds < 0 {
			t.Fatalf("invalid %s duration %q", name, duration)
		}
		found++
	}
	if found != 1 {
		t.Fatalf("want one %s duration, got %v", name, header.Values(timingHeader))
	}
}

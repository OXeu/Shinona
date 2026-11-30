package main

import (
	"net/http"
	"testing"
)

func TestBenchmarkTimingParsesCallCounts(t *testing.T) {
	response := benchmarkResponse{
		header:  http.Header{"Server-Timing": {`mysql;dur=1.250;desc="calls=2", app;dur=2.500`}},
		trailer: http.Header{"Server-Timing": {`mysql;dur=0.500;desc="calls=3"`}},
	}
	phases := response.serverTiming()
	if phases["mysql"] != 1.75 || phases["app"] != 2.5 {
		t.Fatalf("recorded phases = %v", phases)
	}
}

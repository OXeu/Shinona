package mcp

import (
	"strings"
	"testing"

	"github.com/OXeu/shinona/internal/sandbox"
)

func TestToolTextPreservesOutputBeyondDefaultLimit(t *testing.T) {
	var text strings.Builder
	value := strings.Repeat("界", sandbox.DefaultOutputLimit)
	if appendToolText(&text, value) || text.String() != value {
		t.Fatal("tool output was truncated at the sandbox default")
	}
}

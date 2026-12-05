package pigo

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"unicode/utf8"
	"uuid"

	"github.com/sky-valley/pi/agent"
	"github.com/sky-valley/pi/ai"

	"github.com/OXeu/shinona/internal/sandbox"
)

const (
	toolOutputRoot       = "/tmp/.shinona-tool-outputs"
	toolOutputChunkBytes = 48 << 10
	outputNotice         = "\n\n[Tool output truncated]"
)

const startToolOutputScript = `
umask 077
mkdir -p -m 700 "$1" || exit 1
find "$1" -maxdepth 1 -type f \( -name '*.txt' -o -name '*.tmp' \) -mmin +60 -delete 2>/dev/null || :
(set -C; : > "$2")
`

const appendToolOutputScript = `printf '%s' "$2" | base64 -d >> "$1"`
const finishToolOutputScript = `mv -f "$1" "$2"`

func withToolOutputOverflow(tool agent.AgentTool, workspace sandbox.Workspace, limit int) agent.AgentTool {
	execute := tool.Execute
	tool.Execute = func(ctx context.Context, id string, args map[string]any, update agent.ToolUpdateFunc) (agent.AgentToolResult, error) {
		result, err := execute(ctx, id, args, update)
		if err != nil {
			return result, err
		}
		text := ai.ContentText(result.Content)
		output := overflowToolText(ctx, workspace, text, limit)
		if output != text {
			content := ai.ContentList{ai.TextContent{Text: output}}
			for _, block := range result.Content {
				if _, ok := block.(ai.TextContent); !ok {
					content = append(content, block)
				}
			}
			result.Content = content
		}
		return result, nil
	}
	return tool
}

func overflowToolText(ctx context.Context, workspace sandbox.Workspace, text string, limit int) string {
	text = strings.ToValidUTF8(text, "�")
	if len(text) <= limit {
		return text
	}
	prefix := outputPrefix(text, limit)
	path, ok := spillToolOutput(ctx, workspace, text)
	if !ok {
		return prefix + fmt.Sprintf("%s %d bytes total. Could not save the full output to a temporary file.", outputNotice, len(text))
	}
	return prefix + fmt.Sprintf("%s %d bytes total. Use grep or shell tools to inspect the full output: %s", outputNotice, len(text), path)
}

func outputPrefix(text string, limit int) string {
	text = strings.ToValidUTF8(text, "�")
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}

func spillToolOutput(ctx context.Context, workspace sandbox.Workspace, text string) (string, bool) {
	if workspace == nil || ctx.Err() != nil {
		return "", false
	}
	path := toolOutputRoot + "/" + uuid.New().String() + ".txt"
	temporary := path + ".tmp"
	if !execToolOutput(ctx, workspace, startToolOutputScript, toolOutputRoot, temporary) {
		return "", false
	}
	for offset := 0; offset < len(text); offset += toolOutputChunkBytes {
		chunk := text[offset:min(offset+toolOutputChunkBytes, len(text))]
		encoded := base64.StdEncoding.EncodeToString([]byte(chunk))
		if !execToolOutput(ctx, workspace, appendToolOutputScript, temporary, encoded) {
			return "", false
		}
	}
	if !execToolOutput(ctx, workspace, finishToolOutputScript, temporary, path) {
		return "", false
	}
	return path, true
}

func execToolOutput(ctx context.Context, workspace sandbox.Workspace, script string, args ...string) bool {
	if ctx.Err() != nil {
		return false
	}
	result, err := workspace.Exec(ctx, sandbox.Command{Program: "sh", Args: append([]string{"-c", script, "sh"}, args...)})
	return err == nil && result.ExitCode == 0
}

func durableOutputNotice(result sandbox.Result) string {
	var paths []string
	if result.StdoutPath != "" {
		paths = append(paths, streamOutputPath("stdout", result.StdoutPath, result.StdoutBytes))
	}
	if result.StderrPath != "" {
		paths = append(paths, streamOutputPath("stderr", result.StderrPath, result.StderrBytes))
	}
	if len(paths) == 0 {
		return outputNotice + " Full command output is unavailable."
	}
	return outputNotice + " Use grep or shell tools to inspect the full command output:\n" + strings.Join(paths, "\n")
}

func streamOutputPath(stream, path string, size int64) string {
	if size > 0 {
		return fmt.Sprintf("%s (%d bytes): %s", stream, size, path)
	}
	return stream + ": " + path
}

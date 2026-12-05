package pigo

import (
	"bytes"
	"compress/gzip"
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

const startGzipToolOutputScript = `
umask 077
mkdir -p -m 700 "$1" || exit 1
find "$1" -maxdepth 1 -type f \( -name '*.txt' -o -name '*.tmp' \) -mmin +60 -delete 2>/dev/null || :
command -v gzip >/dev/null 2>&1 || exit 1
(set -C; : > "$2")
`

const finishGzipToolOutputScript = `
umask 077
if gzip -dc "$1" > "$2" && mv -f "$2" "$3" && rm -f "$1"; then
    exit 0
fi
rm -f "$1" "$2"
exit 1
`

const cleanupGzipToolOutputScript = `rm -f "$1"`

type toolOutputStatus uint8

const (
	toolOutputOK toolOutputStatus = iota
	toolOutputCommandFailed
	toolOutputAborted
)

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
	if compressed := compressToolOutput(text); compressed != "" {
		switch spillGzipToolOutput(ctx, workspace, path, compressed) {
		case toolOutputOK:
			return path, true
		case toolOutputAborted:
			return "", false
		}
	}
	temporary := path + ".tmp"
	if execToolOutput(ctx, workspace, startToolOutputScript, toolOutputRoot, temporary) != toolOutputOK {
		return "", false
	}
	if appendToolOutputChunks(ctx, workspace, temporary, text) != toolOutputOK {
		return "", false
	}
	if execToolOutput(ctx, workspace, finishToolOutputScript, temporary, path) != toolOutputOK {
		return "", false
	}
	return path, true
}

func compressToolOutput(text string) string {
	if len(text) <= toolOutputChunkBytes {
		return ""
	}
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	_, writeErr := writer.Write([]byte(text))
	closeErr := writer.Close()
	if writeErr != nil || closeErr != nil || toolOutputChunkCount(compressed.Len()) >= toolOutputChunkCount(len(text)) {
		return ""
	}
	return compressed.String()
}

func toolOutputChunkCount(size int) int {
	return (size + toolOutputChunkBytes - 1) / toolOutputChunkBytes
}

func spillGzipToolOutput(ctx context.Context, workspace sandbox.Workspace, path, compressed string) toolOutputStatus {
	staging := path + ".gz.tmp"
	if status := execToolOutput(ctx, workspace, startGzipToolOutputScript, toolOutputRoot, staging); status != toolOutputOK {
		return status
	}
	if status := appendToolOutputChunks(ctx, workspace, staging, compressed); status != toolOutputOK {
		if status == toolOutputCommandFailed {
			// Only attempt the raw transfer after removing the partial gzip staging file.
			if execToolOutput(ctx, workspace, cleanupGzipToolOutputScript, staging) != toolOutputOK {
				return toolOutputAborted
			}
		}
		return status
	}
	return execToolOutput(ctx, workspace, finishGzipToolOutputScript, staging, path+".tmp", path)
}

func appendToolOutputChunks(ctx context.Context, workspace sandbox.Workspace, path, data string) toolOutputStatus {
	for offset := 0; offset < len(data); offset += toolOutputChunkBytes {
		chunk := data[offset:min(offset+toolOutputChunkBytes, len(data))]
		encoded := base64.StdEncoding.EncodeToString([]byte(chunk))
		if status := execToolOutput(ctx, workspace, appendToolOutputScript, path, encoded); status != toolOutputOK {
			return status
		}
	}
	return toolOutputOK
}

func execToolOutput(ctx context.Context, workspace sandbox.Workspace, script string, args ...string) toolOutputStatus {
	if ctx.Err() != nil {
		return toolOutputAborted
	}
	result, err := workspace.Exec(ctx, sandbox.Command{Program: "sh", Args: append([]string{"-c", script, "sh"}, args...)})
	if err != nil || ctx.Err() != nil {
		return toolOutputAborted
	}
	if result.ExitCode != 0 {
		return toolOutputCommandFailed
	}
	return toolOutputOK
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

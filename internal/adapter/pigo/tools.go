package pigo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/sky-valley/pi/agent"
	"github.com/sky-valley/pi/ai"

	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
)

func remoteAgentTool(remote run.Tool) (agent.AgentTool, error) {
	var parameters ai.Schema
	if err := json.Unmarshal(remote.Schema, &parameters); err != nil {
		return agent.AgentTool{}, fmt.Errorf("decode tool %q schema: %w", remote.Name, err)
	}
	return agent.AgentTool{
		Name: remote.Name, Label: remote.Label, Description: remote.Description, Parameters: &parameters,
		Execute: func(ctx context.Context, _ string, args map[string]any, _ agent.ToolUpdateFunc) (agent.AgentToolResult, error) {
			output, err := remote.Execute(ctx, args)
			result := textResult(output.Text)
			result.IsError = output.IsError
			return result, err
		},
	}, nil
}

func tools(workspace sandbox.Workspace, writable bool, step *stepToolControl, limit int) []agent.AgentTool {
	read := []agent.AgentTool{{
		Name: "read", Label: "read", Description: "Read a text file at a workspace-relative path.",
		Parameters: toolParameters(ai.Prop("path", ai.String())),
		Execute: func(ctx context.Context, _ string, args map[string]any, _ agent.ToolUpdateFunc) (agent.AgentToolResult, error) {
			data, err := workspace.ReadFile(ctx, args["path"].(string))
			return textResult(string(data)), err
		},
	}}
	if !writable {
		return read
	}
	return append(read,
		agent.AgentTool{
			Name: "write", Label: "write", Description: "Write text to a workspace-relative path.",
			Parameters: toolParameters(ai.Prop("path", ai.String()), ai.Prop("content", ai.String())),
			Execute: func(ctx context.Context, _ string, args map[string]any, _ agent.ToolUpdateFunc) (agent.AgentToolResult, error) {
				err := workspace.WriteFile(ctx, args["path"].(string), []byte(args["content"].(string)))
				return textResult("File written."), err
			},
		},
		agent.AgentTool{
			Name: "bash", Label: "bash", Description: "Run a shell command in the workspace. Uses Bash if available, or POSIX sh.",
			Parameters: toolParameters(ai.Prop("command", ai.String())),
			Execute: func(ctx context.Context, id string, args map[string]any, update agent.ToolUpdateFunc) (agent.AgentToolResult, error) {
				command := args["command"].(string)
				if command == "" {
					return agent.AgentToolResult{}, errors.New("command must be nonempty")
				}
				return executeBash(ctx, workspace, step, id, command, limit, update)
			},
		},
	)
}

func toolParameters(fields ...ai.Field) *ai.Schema {
	parameters := ai.Object(fields...)
	parameters.AdditionalAllowed = new(false)
	return parameters
}

func executeBash(ctx context.Context, workspace sandbox.Workspace, step *stepToolControl, id, command string,
	limit int, update agent.ToolUpdateFunc,
) (agent.AgentToolResult, error) {
	start := time.Now()
	shell := sandbox.Shell("-c", command)
	shell.StdoutLimit = min(limit, sandbox.MaxFileBytes)
	result, err := runBash(ctx, workspace, step, id, shell, update)
	if errors.Is(err, sandbox.ErrDurableDetached) {
		return agent.AgentToolResult{}, err
	}
	if err != nil {
		heading := fmt.Sprintf("Command failed after %s without an exit code.\n%s",
			time.Since(start).Round(time.Millisecond), clipPart(err.Error(), 1024))
		return toolFailure(finalFailedCommandOutput(ctx, workspace, result, heading, limit)), nil
	}
	if result.ExitCode != 0 {
		heading := fmt.Sprintf("Command exited with code %d.", result.ExitCode)
		if result.ExitDetail != "" {
			heading += " " + clipPart(result.ExitDetail, 1024)
		}
		return toolFailure(finalFailedCommandOutput(ctx, workspace, result, heading, limit)), nil
	}
	text := fmt.Sprintf("Exit code: %d\nstdout:\n%s\nstderr:\n%s", result.ExitCode, result.Stdout, result.Stderr)
	if result.Truncated {
		return textResult(outputPrefix(text, limit) + durableOutputNotice(result)), nil
	}
	return textResult(overflowToolText(ctx, workspace, text, limit)), nil
}

const streamPreview = 3 << 10

func commandStreamsClipped(result sandbox.Result) bool {
	return result.Truncated || len(result.Stderr) > streamPreview || len(result.Stdout) > streamPreview
}

func finalFailedCommandOutput(ctx context.Context, workspace sandbox.Workspace, result sandbox.Result,
	heading string, limit int,
) string {
	if result.Truncated || (commandStreamsClipped(result) && (result.StdoutPath != "" || result.StderrPath != "")) {
		return failedCommandOutput(result, heading, limit)
	}
	return overflowToolText(ctx, workspace, heading+failedCommandStreams(result, 0), limit)
}

func failedCommandOutput(result sandbox.Result, heading string, limit int) string {
	// Keep both streams in the transcript preview. stderr often holds the cause.
	text := heading + failedCommandStreams(result, streamPreview)
	if commandStreamsClipped(result) || len(text) > limit {
		return outputPrefix(text, limit) + durableOutputNotice(result)
	}
	return strings.ToValidUTF8(text, "�")
}

func failedCommandStreams(result sandbox.Result, preview int) string {
	var output strings.Builder
	if result.Stderr != "" {
		stderr := result.Stderr
		if preview > 0 {
			stderr = clipPart(stderr, preview)
		}
		fmt.Fprintf(&output, "\nstderr:\n%s", stderr)
	}
	if result.Stdout != "" {
		stdout := result.Stdout
		if preview > 0 {
			stdout = clipPart(stdout, preview)
		}
		fmt.Fprintf(&output, "\nstdout:\n%s", stdout)
	}
	return output.String()
}

func textResult(text string) agent.AgentToolResult {
	return agent.AgentToolResult{Content: ai.ContentList{ai.TextContent{Text: text}}}
}

func toolFailure(text string) agent.AgentToolResult {
	return agent.AgentToolResult{Content: ai.ContentList{ai.TextContent{Text: text}}, IsError: true}
}

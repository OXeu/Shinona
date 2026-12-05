package pigo

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/sky-valley/pi/agent"
	"github.com/sky-valley/pi/ai"

	"github.com/OXeu/shinona/internal/run"
)

const (
	partBytes     = 8 << 10
	argumentBytes = 4 << 10
)

type partProjection struct {
	parts     []run.TurnPart
	toolCalls map[string]int
}

func (p *partProjection) addMessage(entry agent.AgentMessage, omitText bool) {
	if result, ok := entry.(ai.ToolResultMessage); ok {
		p.finishTool(result)
		return
	}
	message := assistantMessage(entry)
	if message == nil {
		return
	}
	clear(p.toolCalls)
	for _, block := range message.Content {
		if call, ok := block.(ai.ToolCall); ok && call.Name != "" {
			p.toolCalls[call.ID] = len(p.parts)
			p.parts = append(p.parts, toolPart(call.Name, call.Arguments, run.Queued))
			continue
		}
		if part, ok := textPart(block, false); ok && (part.Kind != "text" || !omitText) {
			p.parts = append(p.parts, part)
		}
	}
}

func (p *partProjection) finishTool(result ai.ToolResultMessage) {
	index, found := p.toolCalls[result.ToolCallID]
	if !found {
		return
	}
	part := &p.parts[index]
	if result.IsError {
		part.Status = string(run.Failed)
		part.Output = toolOutput(result.Content)
		return
	}
	switch details := result.Details.(type) {
	case renderedUI:
		*part = uiPart(details)
	case publishedArtifact:
		*part = run.TurnPart{Kind: "artifact", Tool: publishArtifact, Status: "completed", Text: details.label, Output: details.metadata}
	default:
		part.Status = string(run.Succeeded)
		part.Output = toolOutput(result.Content)
	}
}

func textPart(block ai.Content, streaming bool) (run.TurnPart, bool) {
	switch block := block.(type) {
	case ai.TextContent:
		if block.Text != "" {
			return run.TurnPart{Kind: "text", Text: clipPart(block.Text, partBytes)}, true
		}
	case ai.ThinkingContent:
		if !block.Redacted && block.Thinking != "" {
			part := run.TurnPart{Kind: "thinking", Text: clipPart(block.Thinking, partBytes)}
			if streaming {
				part.Status = string(run.Running)
				// Use the untruncated UTF-8 text. The endpoint does not report
				// per-block token usage as it streams.
				part.EstimatedTokens = clampTokenCount((len(block.Thinking) + 3) / 4)
			}
			return part, true
		}
	}
	return run.TurnPart{}, false
}

func uiPart(display renderedUI) run.TurnPart {
	return run.TurnPart{Kind: "ui", Tool: arrowView.Format, Text: display.summary, Output: display.source}
}

func toolPart(name string, args map[string]any, status run.Status) run.TurnPart {
	return run.TurnPart{Kind: "tool", Tool: clipPart(name, 256), Input: argumentPreview(args), Status: string(status)}
}

func argumentPreview(args map[string]any) string {
	raw, _ := json.Marshal(args)
	return clipPart(string(raw), argumentBytes)
}

func toolOutput(blocks ai.ContentList) string {
	var text strings.Builder
	for _, block := range blocks {
		item, ok := block.(ai.TextContent)
		if !ok || item.Text == "" {
			continue
		}
		if text.Len() >= partBytes-1 {
			break
		}
		if text.Len() > 0 {
			text.WriteByte('\n')
		}
		remaining := partBytes - text.Len()
		text.WriteString(clipToolOutput(item.Text, remaining))
	}
	return text.String()
}

func clipToolOutput(text string, limit int) string {
	if len(text) > limit {
		if prefix, notice, found := strings.CutLast(text, outputNotice); found {
			footer := outputNotice + notice
			if len(footer) < limit {
				return outputPrefix(prefix, limit-len(footer)) + footer
			}
		}
	}
	return clipPart(text, limit)
}

func clipPart(text string, limit int) string {
	text = strings.ToValidUTF8(text, "�")
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit] + "…"
}

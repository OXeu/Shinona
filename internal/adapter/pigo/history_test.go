package pigo

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sky-valley/pi/ai"

	"github.com/OXeu/shinona/internal/run"
)

func TestLoadsStoredConversationHistory(t *testing.T) {
	const data = `[
		{"role":"assistant","api":"openai-completions","provider":"openai","model":"before","stopReason":"toolUse",
		 "content":[{"type":"thinking","thinking":"Read the file.","thinkingSignature":"reasoning_content"},
		            {"type":"toolCall","id":"call_1","name":"read","arguments":{"path":"test.txt"}}]},
		{"role":"toolResult","toolCallId":"call_1","toolName":"read","content":[{"type":"text","text":"file contents"}]},
		{"role":"assistant","api":"openai-completions","provider":"openai","model":"before","stopReason":"stop",
		 "content":[{"type":"text","text":"I read the file."}]}
	]`
	history, err := conversationHistory([]run.Exchange{{Prompt: "Inspect.", AgentMessages: []byte(data)}},
		ai.Model{Api: ai.APIOpenAICompletions, Provider: "openai", ID: "before"})
	if err != nil || len(history.messages) != 4 {
		t.Fatalf("replay stored history: %v, %v", history, err)
	}
	response := assistantMessage(history.messages[1])
	thinking, ok := response.Content[0].(ai.ThinkingContent)
	if !ok || thinking.ThinkingSignature != "reasoning_content" {
		t.Fatalf("lost thinking signature: %+v", response.Content)
	}
	call, ok := response.Content[1].(ai.ToolCall)
	tool, isResult := history.messages[2].(ai.ToolResultMessage)
	if !ok || !isResult || call.Arguments["path"] != "test.txt" ||
		call.ID != tool.ToolCallID || ai.ContentText(tool.Content) != "file contents" {
		t.Fatalf("lost tool call or matching result: %+v, %+v", call, tool)
	}
}

func TestAgentPersistsNewCompactionWithinTheSameMillisecond(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const firstSummary = "First snapshot."
		const latestSummary = "Snapshot after more work."
		const finalAnswer = "Inspection complete."
		fixture := scriptedAgent(t,
			ai.AssistantMessage{Content: ai.ContentList{ai.TextContent{Text: firstSummary}}},
			ai.AssistantMessage{
				StopReason: ai.StopToolUse,
				Usage:      ai.Usage{Input: 41_000, Output: 21_000},
				Content: ai.ContentList{
					ai.TextContent{Text: strings.Repeat("More evidence. ", 6_000)},
					ai.ToolCall{ID: "read-file", Name: "read", Arguments: map[string]any{"path": "answer.txt"}},
				},
			},
			ai.AssistantMessage{Content: ai.ContentList{ai.TextContent{Text: latestSummary}}},
			ai.AssistantMessage{Content: ai.ContentList{ai.TextContent{Text: "The current request still needs the answer."}}},
			ai.AssistantMessage{Content: ai.ContentList{ai.TextContent{Text: finalAnswer}}},
		)
		fixture.model.ContextWindow = 50_000
		started := time.Now()
		result, err := runSteps(t.Context(), fixture, run.Input{
			Prompt: "Read answer.txt.",
			History: []run.Exchange{
				{Prompt: strings.Repeat("Past requirements. ", 8_000), Output: "Previous answer."},
				{Prompt: strings.Repeat("Recent instructions. ", 4_000), Output: "Ready."},
			},
		}, &recordingWorkspace{path: "answer.txt", text: "The answer."})
		if err != nil || result.Output != finalAnswer || time.Since(started) != 0 {
			t.Fatalf("Pi did not finish two compactions at the same instant: %q, %v, elapsed %v", result.Output, err, time.Since(started))
		}
		messages, boundary, err := decodeCompactedContext(result.CompactedContext)
		if err != nil || boundary == 0 || boundary >= len(messages) {
			t.Fatalf("missing compaction snapshot or model response: %d / %d, %v", boundary, len(messages), err)
		}
		summary, ok := savedPiSummary(messages[0])
		if !ok || !strings.Contains(summary, latestSummary) || strings.Contains(summary, firstSummary) {
			t.Fatalf("saved the wrong Pi compaction: %q", summary)
		}
		if reply := assistantMessage(messages[boundary]); reply == nil || ai.ContentText(reply.Content) != finalAnswer {
			t.Fatalf("the final reply did not stay after the latest boundary: %+v", reply)
		}
	})
}

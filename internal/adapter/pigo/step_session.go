package pigo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/sky-valley/pi/agent"
	"github.com/sky-valley/pi/ai"
	"github.com/sky-valley/pi/coding"

	"github.com/OXeu/shinona/internal/run"
)

func (a *Agent) newSession(input run.Input, model ai.Model, reasoning agent.ThinkingLevel,
	loadout toolLoadout, report func(run.ContextUsage),
) (*coding.Session, ai.SystemMessage, error) {
	options := coding.SessionOptions{
		Model: &model, Cwd: "/", Tools: loadout.tools, SystemPrompt: loadout.prompt,
		ThinkingLevel: reasoning, Compaction: coding.DefaultCompactionSettings(),
	}
	if input.OwnerID != "" && input.SessionID != "" {
		// Keep provider affinity across turns without sending the app's IDs.
		digest := sha256.Sum256([]byte(input.OwnerID + "\x00" + input.SessionID))
		options.SessionID = hex.EncodeToString(digest[:])
	}
	if a.endpoint != nil {
		options.StreamFn = func(ctx context.Context, model *ai.Model, conversation ai.TranscriptContext,
			options *ai.SimpleStreamOptions,
		) *ai.AssistantMessageEventStream {
			return a.endpoint.stream(ctx, model, conversation, options, report)
		}
	}
	session, err := coding.NewSession(options)
	if err != nil {
		return nil, ai.SystemMessage{}, fmt.Errorf("create Pi session: %w", err)
	}

	engine := session.Agent
	engine.SetThinkingLevel(reasoning)
	engine.ToolExecution = agent.ToolSequential

	// Prompt the engine with the sandbox's explicit instructions. The coding
	// session's CLI prompt builder also reads context and skills from the host.
	declarations := make([]ai.Tool, 0, len(loadout.tools))
	for _, tool := range loadout.tools {
		declarations = append(declarations, ai.ToToolDeclaration(ai.Tool{
			Name: tool.Name, Description: tool.Description, Parameters: tool.Parameters, ConstrainedSampling: tool.ConstrainedSampling,
		}))
	}
	prompt, _ := ai.CreateInitialSystemMessage(loadout.prompt, declarations)
	return session, prompt, nil
}

func userMessage(input run.Input) ai.UserMessage {
	prompt := input.Prompt
	if system := input.Payload.System; system != nil {
		prompt = run.FormatSystemMessageXML(system, prompt)
	}
	content := ai.ContentList{ai.TextContent{Text: prompt}}
	for _, image := range imageBlocks(input.Payload.Images) {
		content = append(content, image)
	}
	return ai.UserMessage{Content: content, Timestamp: time.Now().UnixMilli()}
}

func steeringMessages(messages []string) []agent.AgentMessage {
	if len(messages) == 0 {
		return nil
	}
	timestamp := time.Now().UnixMilli()
	result := make([]agent.AgentMessage, len(messages))
	for i, message := range messages {
		result[i] = ai.NewUserText(message, timestamp)
	}
	return result
}

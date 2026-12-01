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

type sessionExecution struct {
	messages        []agent.AgentMessage
	compacted       []agent.AgentMessage
	afterCompaction []agent.AgentMessage
}

func (a *Agent) newSession(input run.Input, model ai.Model, reasoning agent.ThinkingLevel,
	loadout toolLoadout,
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
			return a.endpoint.stream(ctx, model, conversation, options, input.ReportContext)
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

func (a *Agent) runSession(ctx context.Context, input run.Input, model ai.Model, reasoning agent.ThinkingLevel,
	loadout toolLoadout, history sessionHistory,
) (sessionExecution, error) {
	session, prompt, err := a.newSession(input, model, reasoning, loadout)
	if err != nil {
		return sessionExecution{}, err
	}
	engine := session.Agent
	initial := history.load(session, prompt)

	// Pi reapplies the same checkpoint until it prunes a larger prefix or
	// stamps the initial compaction. Two compactions can share a timestamp.
	transform := engine.TransformContext
	checkpointTime := prompt.Timestamp
	prunedMessages := 0
	var projection []agent.AgentMessage
	var projectedThrough int
	engine.TransformContext = func(ctx context.Context, messages []agent.AgentMessage) []agent.AgentMessage {
		projected := transform(ctx, messages)
		pruned := len(messages) - len(projected)
		if head, ok := ai.GetInitialSystemMessage(projected); ok && (head.Timestamp != checkpointTime || pruned > prunedMessages) {
			checkpointTime, prunedMessages = head.Timestamp, pruned
			projection, projectedThrough = projected, len(messages)
		}
		return projected
	}

	// Feed delivered steering into Pi as normal user messages. PrepareNextTurn
	// replaces the CLI prompt refresh with the complete batch, in queue order.
	var pending []agent.AgentMessage
	engine.PrepareNextTurn = func(agent.AgentTurnContext) *agent.AgentLoopTurnUpdate {
		update := &agent.AgentLoopTurnUpdate{Messages: pending}
		pending = nil
		return update
	}
	engine.FinishTurn = func(ctx context.Context, turn agent.AgentTurnContext) agent.AgentTurnDecision {
		if ctx.Err() != nil || !successfulResponse(turn.Message) {
			return ""
		}
		if len(turn.ToolResults) > 0 {
			pending = steeringMessages(input.Steering.Drain())
		} else {
			pending = steeringMessages(input.Steering.Finish(ctx))
		}
		if len(pending) > 0 {
			return agent.TurnContinue
		}
		return ""
	}
	reportLive := liveParts(input.ReportParts, input.FinalizeParts)
	defer session.Subscribe(func(_ context.Context, event agent.AgentEvent) error {
		reportLive(event)
		return nil
	})()
	prompts := []agent.AgentMessage{userMessage(input)}
	prompts = append(prompts, steeringMessages(input.Steering.Drain())...)
	err = engine.PromptMessages(ctx, prompts)
	transcript := session.History()
	execution := sessionExecution{messages: transcript[initial:]}
	if projection != nil {
		execution.compacted = projection
		execution.afterCompaction = transcript[projectedThrough:]
	}
	return execution, err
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

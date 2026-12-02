// Package sessiontransfer encodes session transcripts and serves turn attachments.
package sessiontransfer

import (
	"time"

	"github.com/OXeu/shinona/internal/adapter/sessiontransfer/sessionpb"
	"github.com/OXeu/shinona/internal/run"
)

// TranscriptExportMediaType identifies a stream of varint-delimited Protobuf frames.
const TranscriptExportMediaType = "application/vnd.shinona.transcript-stream+protobuf"

func Summary(session run.Session) *sessionpb.SessionSummary {
	return &sessionpb.SessionSummary{
		Id: session.ID, ProjectId: optionalText(session.ProjectID), Title: session.Title,
		DefaultTitle: session.TurnCount == 0 && !session.CustomTitle,
		TurnCount:    int32(session.TurnCount), UpdatedAt: session.UpdatedAt.Format(time.RFC3339Nano),
		Pinned: session.Pinned, Active: session.Active, Unread: session.Unread,
	}
}

func RunOptions(options *run.Options) *sessionpb.RunOptions {
	if options == nil {
		return nil
	}
	return &sessionpb.RunOptions{Model: options.Model, Permission: options.Permission,
		Thinking: options.Thinking, McpServers: options.SelectedMCPServers(), ArrowJs: options.ArrowJS,
		A2A: options.A2A, Webhook: options.Webhook, Tools: options.Tools, CustomTools: options.CustomTools,
		SystemPrompt: options.SystemPrompt, Schedule: options.Schedule, Notify: options.Notify}
}

func Turn(item run.Run) *sessionpb.Turn {
	result := &sessionpb.Turn{
		Id: item.ID, Sequence: int32(item.Sequence), Prompt: item.Prompt,
		Status: string(item.Status), Policy: optionalText(string(item.Policy)), Output: item.Output,
		CreatedAt: item.CreatedAt.Format(time.RFC3339Nano), UpdatedAt: item.UpdatedAt.Format(time.RFC3339Nano),
		Model: item.Payload.Options.Model, ContextTokens: int32(item.ContextTokens), ContextWindow: int32(item.ContextWindow),
		System:      systemMessage(item.Payload.System),
		LiveContext: contextUsage(item.LiveContext),
		Attachments: make([]string, len(item.Payload.Images)),
		Steering:    steeringMessages(item.Steering),
		Parts:       make([]*sessionpb.TurnPart, len(item.Parts)),
	}
	if item.StartedAt != nil {
		result.StartedAt = new(item.StartedAt.Format(time.RFC3339Nano))
	}
	if usage := item.TokenUsage; usage != nil {
		result.TokenUsage = &sessionpb.TokenUsage{Input: usage.Input, Cached: usage.Cached, Output: usage.Output}
	}
	for i, image := range item.Payload.Images {
		result.Attachments[i] = image.Name
	}
	for i, part := range item.Parts {
		result.Parts[i] = turnPart(part)
	}
	return result
}

func systemMessage(message *run.SystemMessage) *sessionpb.SystemMessage {
	if message == nil {
		return nil
	}
	return &sessionpb.SystemMessage{
		Kind: message.Kind, Title: message.Title, Reason: message.Reason, Source: message.Source,
		WebhookId: message.WebhookID, WebhookName: message.WebhookName, Caller: message.Caller,
		CallerAgentId: message.CallerAgentID, TaskId: message.TaskID, Method: message.Method,
		Path: message.Path, ContentType: message.ContentType, CallCount: message.CallCount, MaxCalls: message.MaxCalls,
		ScheduleId: message.ScheduleID, ScheduleName: message.ScheduleName, ScheduleRunId: message.ScheduleRunID,
	}
}

func DecodeSystemMessage(message *sessionpb.SystemMessage) *run.SystemMessage {
	if message == nil {
		return nil
	}
	return &run.SystemMessage{
		Kind: message.Kind, Title: message.Title, Reason: message.Reason, Source: message.Source,
		WebhookID: message.WebhookId, WebhookName: message.WebhookName, Caller: message.Caller,
		CallerAgentID: message.CallerAgentId, TaskID: message.TaskId, Method: message.Method,
		Path: message.Path, ContentType: message.ContentType, CallCount: message.CallCount, MaxCalls: message.MaxCalls,
		ScheduleID: message.ScheduleId, ScheduleName: message.ScheduleName, ScheduleRunID: message.ScheduleRunId,
	}
}

func contextUsage(usage run.ContextUsage) *sessionpb.ContextUsage {
	if usage.Tokens == 0 {
		return nil
	}
	return &sessionpb.ContextUsage{Tokens: usage.Tokens, Window: usage.Window, Estimated: usage.Estimated}
}

func SandboxSettings(settings run.Settings) *sessionpb.SandboxSettings {
	result := &sessionpb.SandboxSettings{Available: make([]string, len(settings.Available)), Selected: optionalText(string(settings.Selected))}
	for i, policy := range settings.Available {
		result.Available[i] = string(policy)
	}
	return result
}

func steeringMessages(messages []run.SteeringMessage) []*sessionpb.SteeringMessage {
	result := make([]*sessionpb.SteeringMessage, len(messages))
	for i, message := range messages {
		result[i] = &sessionpb.SteeringMessage{Id: message.ID, Text: message.Text, Delivered: message.Delivered}
	}
	return result
}

func turnPart(part run.TurnPart) *sessionpb.TurnPart {
	return &sessionpb.TurnPart{
		Kind: part.Kind, Text: part.Text, Tool: part.Tool, Input: part.Input, Output: part.Output,
		Status: part.Status, EstimatedTokens: part.EstimatedTokens,
	}
}

func optionalText(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

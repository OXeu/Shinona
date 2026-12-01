package pigo

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/sky-valley/pi/ai"
	"github.com/sky-valley/pi/ai/providers"

	"github.com/OXeu/shinona/internal/run"
)

const modelIdleDiagnostic = "model_idle"

func (e *Endpoint) stream(ctx context.Context, model *ai.Model, input ai.TranscriptContext,
	options *ai.SimpleStreamOptions, report func(run.ContextUsage),
) *ai.AssistantMessageEventStream {
	request, cancel := context.WithCancelCause(ctx)
	httpContext, cancelHTTP := context.WithCancel(request)
	watchdog := newIdleDrainWatchdog(e.completionIdle, cancel, cancelHTTP)
	var completed jsonCompletionResponse

	opts := *options
	opts.APIKey = e.key
	opts.Identity = &ai.ClientIdentity{Attribution: ai.NoAttribution}
	client := *e.client
	client.Timeout = 0
	opts.HTTPClient = &completionClient{
		Client: &client, httpContext: httpContext, streamLimit: e.streamLimit, completed: &completed,
	}
	opts.OnResponse = completed.capture(opts.OnResponse, request, httpContext, watchdog)
	opts.OnPayload = omitCompletionLimits
	reportUsage := completionUsageReporter(request, model, report)
	opts.OnProviderStreamEvent = trackCompletionProgress(watchdog, reportUsage)

	source := providers.StreamSimpleOpenAICompletions(request, model, input, &opts)
	output := ai.NewAssistantMessageEventStream()
	go func() {
		defer cancel(nil)
		defer cancelHTTP()
		defer watchdog.stop()
		defer output.End()
		e.relayCompletionEvents(request, source, output, watchdog, &completed, reportUsage)
	}()
	return output
}

func omitCompletionLimits(payload any, _ *ai.Model) (any, error) {
	if body, ok := payload.(map[string]any); ok {
		delete(body, "max_tokens")
		delete(body, "max_completion_tokens")
	}
	return payload, nil
}

func completionUsageReporter(request context.Context, model *ai.Model, report func(run.ContextUsage)) func(int) {
	var lastTokens int
	return func(tokens int) {
		if tokens <= 0 || tokens == lastTokens {
			return
		}
		lastTokens = tokens
		if report != nil && request.Err() == nil {
			report(run.ContextUsage{Tokens: clampTokenCount(tokens), Window: clampTokenCount(model.ContextWindow)})
		}
	}
}

func trackCompletionProgress(watchdog *idleDrainWatchdog, reportUsage func(int)) func(any, *ai.Model) error {
	var generatedHighWater int
	return func(data any, _ *ai.Model) error {
		chunk, _ := data.(ai.OrderedObject)
		var choice ai.OrderedObject
		value, _ := chunk.Get("choices")
		if choices, _ := value.([]any); len(choices) > 0 {
			choice, _ = choices[0].(ai.OrderedObject)
		}
		finish, _ := choice.Get("finish_reason")
		if reason, _ := finish.(string); reason != "" {
			watchdog.startDrain()
		}
		total, generated := completionUsage(chunk, choice)
		if generated > generatedHighWater {
			generatedHighWater = generated
			watchdog.progress()
		}
		reportUsage(total)
		return nil
	}
}

func (e *Endpoint) relayCompletionEvents(request context.Context, source, output *ai.AssistantMessageEventStream,
	watchdog *idleDrainWatchdog, completed *jsonCompletionResponse, reportUsage func(int),
) {
	for event := range source.Events() {
		switch event.Type {
		case ai.EventToolCallStart:
			watchdog.progress()
		case ai.EventTextDelta, ai.EventThinkingDelta, ai.EventToolCallDelta:
			if event.Delta != "" {
				watchdog.progress()
			}
		}
		if event.Type == ai.EventError && event.Error != nil {
			if completed.reply != nil && request.Err() == nil {
				event = completed.emit(output, event.Error, reportUsage)
				if event.Type == ai.EventDone {
					output.Push(event)
					return
				}
			}
			event = e.completionError(request, event, completed.reply)
		}
		output.Push(event)
	}
}

func (e *Endpoint) completionError(request context.Context, event ai.AssistantMessageEvent,
	completed *ai.AssistantMessage,
) ai.AssistantMessageEvent {
	message := event.Error.Clone()
	if completed != nil && request.Err() != nil {
		event.Reason = ai.StopAborted
		message.StopReason = ai.StopAborted
		message.ErrorMessage = request.Err().Error()
	}
	if e.key != "" {
		message.ErrorMessage = strings.ReplaceAll(message.ErrorMessage, e.key, "[redacted]")
		message.RawStopReason = strings.ReplaceAll(message.RawStopReason, e.key, "[redacted]")
	}
	if errors.Is(context.Cause(request), run.ErrModelIdle) {
		event.Reason = ai.StopError
		message.StopReason = ai.StopError
		message.Diagnostics = append(message.Diagnostics, ai.Diagnostic{Type: modelIdleDiagnostic})
	}
	event.Error = message
	return event
}

func completionUsage(chunk, choice ai.OrderedObject) (int, int) {
	value, _ := chunk.Get("usage")
	usage, ok := value.(ai.OrderedObject)
	if !ok {
		// Pi also accepts providers that report usage on the first choice.
		value, _ := choice.Get("usage")
		usage, _ = value.(ai.OrderedObject)
	}
	number := func(field string) int {
		value, _ := usage.Get(field)
		switch count := value.(type) {
		case float64:
			return int(count)
		case json.Number:
			parsed, _ := count.Int64()
			return int(parsed)
		default:
			return 0
		}
	}
	generated := number("completion_tokens")
	total := number("total_tokens")
	if total <= 0 {
		total = number("prompt_tokens") + generated
	}
	return total, generated
}

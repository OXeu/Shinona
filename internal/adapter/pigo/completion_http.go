package pigo

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"

	"github.com/sky-valley/pi/ai"

	"github.com/OXeu/shinona/internal/adapter/httpclient"
)

const (
	maxModelStreamBytes = 32 << 20
	maxModelErrorBytes  = 64 << 10
)

var (
	errCompletedJSON         = errors.New("handled completed JSON response")
	errModelResponseTooLarge = errors.New("model completion exceeds the response size limit")
)

type completionClient struct {
	*http.Client
	httpContext context.Context
	streamLimit int64
	completed   *jsonCompletionResponse
}

// Some compatible endpoints return a JSON completion even when streaming is requested.
func (c *completionClient) Do(req *http.Request) (*http.Response, error) {
	response, err := c.Client.Do(req.WithContext(c.httpContext))
	c.completed.body = nil
	if err != nil {
		return response, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		response.Body = httpclient.MaxBytesBody(response.Body, maxModelErrorBytes, errModelResponseTooLarge)
		return response, nil
	}
	mediaType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if mediaType == "text/event-stream" {
		// Bound the SDK's read-ahead before it has found an event separator.
		response.Body = httpclient.MaxBytesBody(response.Body, c.streamLimit, errModelResponseTooLarge)
	} else {
		c.completed.body = response.Body
	}
	return response, nil
}

type jsonCompletionResponse struct {
	body  io.Reader
	reply *ai.AssistantMessage
}

func (c *jsonCompletionResponse) capture(onResponse func(ai.ProviderResponse, *ai.Model) error,
	request, httpContext context.Context, watchdog *idleDrainWatchdog,
) func(ai.ProviderResponse, *ai.Model) error {
	return func(response ai.ProviderResponse, model *ai.Model) error {
		if onResponse != nil {
			if err := onResponse(response, model); err != nil {
				return err
			}
		}
		if c.body == nil {
			return nil
		}
		body := jsonCompletionReader{
			Reader: c.body, progress: watchdog.progress,
			drained: func() bool { return httpContext.Err() != nil && request.Err() == nil },
		}
		reply, err := decodeJSONCompletion(body, model, watchdog.startDrain)
		if err != nil {
			return err
		}
		if err := request.Err(); err != nil {
			return err
		}
		c.reply = reply
		// The SDK owns the request and closes the body. Stop its SSE reader
		// here and emit a completed Pi message on our stream instead.
		return errCompletedJSON
	}
}

func (c *jsonCompletionResponse) emit(output *ai.AssistantMessageEventStream, sourceError *ai.AssistantMessage,
	reportUsage func(int),
) ai.AssistantMessageEvent {
	reply := c.reply
	reply.Timestamp = sourceError.Timestamp
	reply.DurationMs = sourceError.DurationMs
	reportUsage(contextTokens(reply.Usage))
	output.Push(ai.AssistantMessageEvent{Type: ai.EventStart, Partial: &ai.AssistantMessage{
		Content: ai.ContentList{}, Api: reply.Api, Provider: reply.Provider,
		Model: reply.Model, StopReason: ai.StopPending, Timestamp: reply.Timestamp,
	}})
	return completionEvent(reply)
}

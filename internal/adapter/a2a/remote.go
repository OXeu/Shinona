package a2a

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"uuid"

	"github.com/OXeu/shinona/internal/adapter/httpclient"
	"github.com/OXeu/shinona/internal/pinagent"
)

const (
	rpcBodyLimit = 8 << 20
	pollInterval = time.Second
)

type remoteAgent struct {
	endpoint string
	token    string
}

func (s *Service) readRemoteJSON(req *http.Request, allowPrivate bool, token string, limit int64, dst any) error {
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := s.clientFor(allowPrivate).Do(req)
	if err != nil {
		return remoteRequestError(req.Context(), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("%w: HTTP status %d", pinagent.ErrRemoteFailed, resp.StatusCode)
	}
	data, tooLarge, err := httpclient.ReadBounded(resp.Body, limit)
	if err != nil {
		return remoteRequestError(req.Context(), err)
	}
	if tooLarge {
		return fmt.Errorf("%w: response exceeds %d bytes", pinagent.ErrRemoteFailed, limit)
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return fmt.Errorf("%w: invalid JSON response", pinagent.ErrRemoteFailed)
	}
	return nil
}

func remoteRequestError(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	default:
		// Network errors may include a URL containing credentials in its query.
		return fmt.Errorf("%w: could not read the A2A response", pinagent.ErrRemoteFailed)
	}
}

func (s *Service) callRemote(
	ctx context.Context, owner string, target remoteAgent, old bool, method string, params any,
) (rpcResponse, error) {
	allowPrivate := s.allowsPrivate(ctx, owner)
	endpoint, err := s.endpointURL(target.endpoint, allowPrivate)
	if err != nil {
		return rpcResponse{}, err
	}
	id := uuid.New().String()
	body, err := json.Marshal(struct {
		JSONRPC string `json:"jsonrpc"`
		ID      string `json:"id"`
		Method  string `json:"method"`
		Params  any    `json:"params"`
	}{JSONRPC: rpcVersion, ID: id, Method: method, Params: params})
	if err != nil {
		return rpcResponse{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return rpcResponse{}, fmt.Errorf("%w: could not create A2A request", pinagent.ErrInvalid)
	}
	req.Header.Set("Content-Type", "application/json")
	version := current
	if old {
		version = legacy
	}
	req.Header.Set(a2aVersion, version)
	var response rpcResponse
	if err := s.readRemoteJSON(req, allowPrivate, target.token, rpcBodyLimit, &response); err != nil {
		return rpcResponse{}, err
	}
	var replyID string
	if response.JSONRPC != rpcVersion || json.Unmarshal(response.ID, &replyID) != nil || replyID != id {
		return rpcResponse{}, fmt.Errorf("%w: mismatched JSON-RPC response", pinagent.ErrRemoteFailed)
	}
	hasResult := len(response.Result) != 0 && string(response.Result) != "null"
	if (response.Error != nil) == hasResult {
		return rpcResponse{}, fmt.Errorf("%w: invalid JSON-RPC response", pinagent.ErrRemoteFailed)
	}
	return response, nil
}

func (s *Service) sendRemote(
	ctx context.Context, owner string, target remoteAgent, id, text string, md callMetadata, wait bool,
) (string, taskOutcome, bool) {
	immediate := !wait
	params := sendParams{
		Message:       wireMessage{Role: "ROLE_USER", MessageID: id, Parts: []wirePart{textPart(text, false)}, Metadata: &md},
		Configuration: sendConfig{ReturnImmediately: &immediate},
	}
	response, err := s.callRemote(ctx, owner, target, false, "SendMessage", params)
	if err != nil {
		return "", remoteFailure(err), false
	}
	old := response.Error != nil && response.Error.Code == noSuchMethod
	if old {
		params.Message.Kind, params.Message.Role = "message", "user"
		params.Message.Parts = []wirePart{textPart(text, true)}
		params.Configuration = sendConfig{Blocking: &wait}
		response, err = s.callRemote(ctx, owner, target, true, "message/send", params)
		if err != nil {
			return "", remoteFailure(err), old
		}
	}
	if response.Error != nil {
		return "", rpcFailure(response.Error), old
	}
	taskID, outcome := decodeSendResult(response.Result)
	return taskID, outcome, old
}

func decodeSendResult(raw json.RawMessage) (string, taskOutcome) {
	var result sendResult
	if json.Unmarshal(raw, &result) != nil || (result.Message != nil && result.Task != nil) {
		return "", invalidRemoteResult()
	}
	switch {
	case result.Message != nil:
		return "", messageOutcome(*result.Message)
	case result.Task != nil:
		return result.Task.ID, remoteTaskOutcome(*result.Task)
	}

	// 0.3 returns a bare Task or Message. Some JSON-RPC peers use the same shape for 1.0.
	var task wireTask
	if json.Unmarshal(raw, &task) == nil && task.ID != "" {
		return task.ID, remoteTaskOutcome(task)
	}
	var message wireMessage
	if json.Unmarshal(raw, &message) == nil && (message.Kind == "message" || message.MessageID != "" || message.Parts != nil) {
		return "", messageOutcome(message)
	}
	return "", invalidRemoteResult()
}

func messageOutcome(message wireMessage) taskOutcome {
	if message.Parts == nil {
		return invalidRemoteResult()
	}
	return taskOutcome{state: stateCompleted, reply: partText(message.Parts)}
}

func invalidRemoteResult() taskOutcome {
	return taskOutcome{state: stateFailed, detail: "The A2A peer returned an invalid message or task"}
}

func remoteTaskOutcome(task wireTask) taskOutcome {
	if task.ID == "" {
		return invalidRemoteResult()
	}
	state := strings.ReplaceAll(strings.ToLower(strings.TrimPrefix(task.Status.State, "TASK_STATE_")), "_", "-")
	switch state {
	case stateSubmitted, stateWorking:
		return taskOutcome{}
	case stateCompleted:
		var artifacts []string
		for _, artifact := range task.Artifacts {
			if text := partText(artifact.Parts); text != "" {
				artifacts = append(artifacts, text)
			}
		}
		reply := strings.Join(artifacts, "\n")
		if reply == "" && task.Status.Message != nil {
			reply = partText(task.Status.Message.Parts)
		}
		return taskOutcome{state: stateCompleted, reply: reply}
	case stateFailed, stateCanceled, "rejected", "input-required", "auth-required":
		detail := "The A2A peer reported task state " + state
		if task.Status.Message != nil {
			if text := partText(task.Status.Message.Parts); text != "" {
				detail = text
			}
		}
		return taskOutcome{state: stateFailed, detail: detail}
	default:
		return invalidRemoteResult()
	}
}

func (s *Service) pollRemote(ctx context.Context, owner string, target remoteAgent, id string, old bool) taskOutcome {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	method := "GetTask"
	if old {
		method = "tasks/get"
	}
	for {
		response, err := s.callRemote(ctx, owner, target, old, method, taskParams{ID: id})
		if err != nil {
			return remoteFailure(err)
		}
		if response.Error != nil {
			if !old && response.Error.Code == noSuchMethod {
				old, method = true, "tasks/get"
				continue
			}
			return rpcFailure(response.Error)
		}
		var task wireTask
		if err := json.Unmarshal(response.Result, &task); err != nil || task.ID != id {
			return invalidRemoteResult()
		}
		if outcome := remoteTaskOutcome(task); outcome.state != "" {
			return outcome
		}
		select {
		case <-ctx.Done():
			return remoteFailure(ctx.Err())
		case <-ticker.C:
		}
	}
}

func rpcFailure(fault *rpcError) taskOutcome {
	return taskOutcome{state: stateFailed, detail: fmt.Sprintf("The A2A peer returned JSON-RPC error %d", fault.Code)}
}

func remoteFailure(err error) taskOutcome {
	return taskOutcome{state: stateFailed, detail: err.Error()}
}

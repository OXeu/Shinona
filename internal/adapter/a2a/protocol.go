package a2a

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/OXeu/shinona/internal/pinagent"
)

const (
	rpcVersion    = "2.0"
	a2aVersion    = "A2A-Version"
	invalidJSON   = -32700
	invalidRPC    = -32600
	noSuchMethod  = -32601
	invalidParam  = -32602
	internalRPC   = -32603
	taskNotFound  = -32001
	notCancelable = -32002

	stateSubmitted = "submitted"
	stateWorking   = "working"
	stateCompleted = "completed"
	stateFailed    = "failed"
	stateCanceled  = "canceled"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type callMetadata struct {
	CallerName    string   `json:"callerName,omitempty"`
	CallerAgentID string   `json:"callerAgentId,omitempty"`
	Path          []string `json:"path,omitempty"`
}

type wirePart struct {
	Kind string `json:"kind,omitempty"`
	Text string `json:"text"`
}

type wireMessage struct {
	Kind      string        `json:"kind,omitempty"`
	Role      string        `json:"role,omitempty"`
	MessageID string        `json:"messageId,omitempty"`
	ContextID string        `json:"contextId,omitempty"`
	TaskID    string        `json:"taskId,omitempty"`
	Parts     []wirePart    `json:"parts"`
	Metadata  *callMetadata `json:"metadata,omitempty"`
}

type sendParams struct {
	Message       wireMessage   `json:"message"`
	Configuration sendConfig    `json:"configuration"`
	Metadata      *callMetadata `json:"metadata,omitempty"`
}

type sendConfig struct {
	ReturnImmediately *bool `json:"returnImmediately,omitempty"`
	Blocking          *bool `json:"blocking,omitempty"`
}

func (c sendConfig) nonblocking() bool {
	if c.ReturnImmediately != nil {
		return *c.ReturnImmediately
	}
	return c.Blocking != nil && !*c.Blocking
}

type taskParams struct {
	ID string `json:"id"`
}

type wireTask struct {
	Kind      string         `json:"kind,omitempty"`
	ID        string         `json:"id"`
	ContextID string         `json:"contextId"`
	Status    wireStatus     `json:"status"`
	Artifacts []wireArtifact `json:"artifacts,omitempty"`
}

type wireStatus struct {
	State     string       `json:"state"`
	Message   *wireMessage `json:"message,omitempty"`
	Timestamp *time.Time   `json:"timestamp,omitempty"`
}

type wireArtifact struct {
	ArtifactID string     `json:"artifactId"`
	Name       string     `json:"name,omitempty"`
	Parts      []wirePart `json:"parts"`
}

type sendResult struct {
	Task    *wireTask    `json:"task,omitempty"`
	Message *wireMessage `json:"message,omitempty"`
}

func textPart(text string, old bool) wirePart {
	part := wirePart{Text: text}
	if old {
		part.Kind = "text"
	}
	return part
}

func partText(parts []wirePart) string {
	text := make([]string, 0, len(parts))
	for _, part := range parts {
		if part.Text != "" && (part.Kind == "" || part.Kind == "text") {
			text = append(text, part.Text)
		}
	}
	return strings.Join(text, "\n")
}

func encodeTask(task pinagent.A2ATask, old bool) wireTask {
	out := wireTask{ID: task.ID, ContextID: task.ID, Status: wireStatus{State: task.State}}
	if old {
		out.Kind = "task"
	} else {
		out.Status.State = "TASK_STATE_" + strings.ToUpper(task.State)
	}
	if !task.UpdatedAt.IsZero() {
		out.Status.Timestamp = &task.UpdatedAt
	}
	switch task.State {
	case stateCompleted:
		out.Artifacts = []wireArtifact{{ArtifactID: task.ID, Name: "reply", Parts: []wirePart{textPart(task.ReplyText, old)}}}
	case stateFailed:
		out.Status.Message = &wireMessage{
			Role: "ROLE_AGENT", MessageID: task.ID, ContextID: task.ID, TaskID: task.ID,
			Parts: []wirePart{textPart(task.ErrorText, old)},
		}
		if old {
			out.Status.Message.Kind, out.Status.Message.Role = "message", "agent"
		}
	}
	return out
}

func taskTerminal(state string) bool {
	switch state {
	case stateCompleted, stateFailed, stateCanceled:
		return true
	default:
		return false
	}
}

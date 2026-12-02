package run

import (
	"cmp"
	"encoding/xml"
	"strconv"
)

type SystemMessage struct {
	Kind          string   `json:"kind"` // "webhook", "webhook-destroyed", "a2a", "schedule", or "notice".
	Title         string   `json:"title,omitempty"`
	Reason        string   `json:"reason,omitempty"`
	Source        string   `json:"source,omitempty"`
	WebhookID     string   `json:"webhookId,omitempty"`
	WebhookName   string   `json:"webhookName,omitempty"`
	Caller        string   `json:"caller,omitempty"`
	CallerAgentID string   `json:"callerAgentId,omitempty"`
	TaskID        string   `json:"taskId,omitempty"`
	Method        string   `json:"method,omitempty"`
	Path          string   `json:"path,omitempty"`
	ContentType   string   `json:"contentType,omitempty"`
	CallCount     int64    `json:"callCount,omitempty"`
	MaxCalls      int64    `json:"maxCalls,omitempty"`
	ScheduleID    string   `json:"scheduleId,omitempty"`
	ScheduleName  string   `json:"scheduleName,omitempty"`
	ScheduleRunID string   `json:"scheduleRunId,omitempty"`
	PathHops      []string `json:"pathHops,omitempty"`
}

// FormatSystemMessageXML wraps a system turn for model input.
func FormatSystemMessageXML(msg *SystemMessage, body string) string {
	var message SystemMessage
	if msg != nil {
		message = *msg
	}
	element := struct {
		XMLName       xml.Name `xml:"system-message"`
		Kind          string   `xml:"type,attr"`
		Title         string   `xml:"title,attr,omitempty"`
		Reason        string   `xml:"reason,attr,omitempty"`
		Source        string   `xml:"source,attr,omitempty"`
		WebhookID     string   `xml:"webhook_id,attr,omitempty"`
		WebhookName   string   `xml:"webhook_name,attr,omitempty"`
		Caller        string   `xml:"caller,attr,omitempty"`
		CallerAgentID string   `xml:"caller_agent_id,attr,omitempty"`
		TaskID        string   `xml:"task_id,attr,omitempty"`
		Method        string   `xml:"method,attr,omitempty"`
		Path          string   `xml:"path,attr,omitempty"`
		ContentType   string   `xml:"content_type,attr,omitempty"`
		CallCount     string   `xml:"call_count,attr,omitempty"`
		MaxCalls      string   `xml:"max_calls,attr,omitempty"`
		ScheduleID    string   `xml:"schedule_id,attr,omitempty"`
		ScheduleName  string   `xml:"schedule_name,attr,omitempty"`
		ScheduleRunID string   `xml:"schedule_run_id,attr,omitempty"`
		Body          string   `xml:",chardata"`
	}{
		Kind: cmp.Or(message.Kind, "notice"), Title: message.Title, Reason: message.Reason, Source: message.Source,
		WebhookID: message.WebhookID, WebhookName: message.WebhookName, Caller: message.Caller,
		CallerAgentID: message.CallerAgentID, TaskID: message.TaskID, Method: message.Method,
		Path: message.Path, ContentType: message.ContentType, Body: body,
		ScheduleID: message.ScheduleID, ScheduleName: message.ScheduleName, ScheduleRunID: message.ScheduleRunID,
	}
	if message.CallCount > 0 || message.MaxCalls > 0 {
		element.CallCount = strconv.FormatInt(message.CallCount, 10)
		element.MaxCalls = strconv.FormatInt(message.MaxCalls, 10)
	}
	// All names are fixed and every value is a string, so encoding cannot fail.
	encoded, _ := xml.Marshal(element)
	return string(encoded)
}

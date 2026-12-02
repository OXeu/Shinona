package notify

import (
	"cmp"
	"context"
	"fmt"
	"strings"

	"github.com/OXeu/shinona/internal/run"
)

type ArtifactSummary = run.ArtifactSummary

type ScheduleOutcomeInput struct {
	OwnerID        string
	PinAgentID     string
	ScheduleID     string
	ScheduleName   string
	ScheduleRunID  string
	SessionID      string
	Status         string
	NotifyMode     string
	NotifyChannels []string
	Summary        string
	ErrorText      string
	Artifacts      []ArtifactSummary
}

// NotifyScheduleOutcome reports completed runs according to the schedule's notification mode.
func (s *Service) NotifyScheduleOutcome(ctx context.Context, input ScheduleOutcomeInput) error {
	if !reportsOutcome(input.NotifyMode, input.Status) {
		return nil
	}
	severity, body := severityInfo, cmp.Or(input.Summary, "The scheduled run completed.")
	if input.Status == "failed" {
		severity, body = severityWarn, strings.TrimSpace(strings.Join([]string{input.Summary, input.ErrorText}, "\n"))
		body = cmp.Or(body, "The scheduled run failed.")
	}
	_, err := s.Dispatch(ctx, input.OwnerID, DispatchInput{
		PinAgentID: input.PinAgentID, SessionID: input.SessionID, ScheduleID: input.ScheduleID, ScheduleRunID: input.ScheduleRunID,
		Event: "schedule.outcome", Source: "schedule", Severity: severity, Body: body,
		Title:    fmt.Sprintf("%s %s", cmp.Or(input.ScheduleName, "Scheduled run"), input.Status),
		External: true, ChannelNames: input.NotifyChannels,
		Artifacts: input.Artifacts,
	})
	return err
}

func reportsOutcome(mode, status string) bool {
	return mode == "always" && status == "succeeded" || (mode == "always" || mode == "on_error") && status == "failed"
}

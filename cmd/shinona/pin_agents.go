package main

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/OXeu/shinona/internal/adapter/a2a"
	"github.com/OXeu/shinona/internal/adapter/chatops"
	"github.com/OXeu/shinona/internal/adapter/notify"
	"github.com/OXeu/shinona/internal/adapter/pigo"
	"github.com/OXeu/shinona/internal/adapter/rest"
	"github.com/OXeu/shinona/internal/adapter/schedule"
	"github.com/OXeu/shinona/internal/adapter/sqlstore"
	"github.com/OXeu/shinona/internal/adapter/webhook"
	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

type PinAgentPluginToolSource struct {
	pinAgents     pinagent.AgentStore
	a2a           *a2a.Service
	webhooks      *webhook.Service
	schedules     *schedule.Service
	notifications *notify.Service
}

var _ pigo.PluginToolSource = PinAgentPluginToolSource{}

func (s PinAgentPluginToolSource) OpenPluginTools(ctx context.Context, input run.Input) ([]run.Tool, string, func() error, error) {
	options := input.Payload.Options
	if !options.A2A && !options.Webhook && !options.Schedule && !options.Notify {
		return nil, "", nil, nil
	}
	system := input.Payload.System
	scheduled := system != nil && system.Kind == "schedule" && system.ScheduleID != "" && system.ScheduleRunID != ""
	agent, err := s.pinAgents.GetPinAgentBySession(ctx, input.OwnerID, input.SessionID)
	if scheduled && errors.Is(err, pinagent.ErrNotFound) {
		// Isolated schedule sessions have no Pin Agent of their own.
		var item pinagent.Schedule
		item, err = s.schedules.Schedules.GetSchedule(ctx, input.OwnerID, system.ScheduleID)
		if err == nil {
			agent, err = s.pinAgents.GetPinAgent(ctx, input.OwnerID, item.PinAgentID)
		}
	}
	if errors.Is(err, pinagent.ErrNotFound) {
		return nil, "", nil, nil
	}
	if err != nil {
		return nil, "", nil, err
	}
	var tools []run.Tool
	var sections []string
	if options.A2A {
		tools = append(tools, s.a2a.Tools(agent.OwnerID, agent.ID)...)
		sections = append(sections, a2a.PromptSection())
	}
	if options.Webhook {
		tools = append(tools, s.webhooks.Tools(agent.OwnerID, agent.ID)...)
		sections = append(sections, webhook.PromptSection())
	}
	if options.Schedule {
		tools = append(tools, s.schedules.Tools(agent.OwnerID, agent.ID)...)
		sections = append(sections, schedule.PromptSection())
	}
	if options.Notify {
		if scheduled {
			tools = append(tools, s.notifications.ToolsForScheduledTurn(agent.OwnerID, agent.ID, input.SessionID, *system)...)
		} else {
			tools = append(tools, s.notifications.Tools(agent.OwnerID, agent.ID, input.SessionID)...)
		}
		sections = append(sections, notify.PromptSection())
	}
	return tools, strings.Join(sections, "\n\n"), nil, nil
}

func (r *runtime) pinAgentServices(ctx context.Context, store *sqlstore.PinAgentStore,
	runs *run.Service, logger *slog.Logger,
) *rest.PinAgentServices {
	agents := &a2a.Service{
		Agents: store, Peers: store, Tasks: store, Targets: store, Runner: runs,
		Origin: r.origin.String, Lifetime: ctx, Logger: logger,
		AllowPrivateForOwner: r.allowPrivateEndpoints,
	}
	hooks := &webhook.Service{
		Agents: store, Webhooks: store, Submitter: runs, Origin: r.webhookOrigin.String, Logger: logger,
	}
	chat := &chatops.Service{
		Agents: store, Channels: store, Runner: runs, Origin: r.webhookOrigin.String,
		EnableLongPoll: r.pinSettings.enableLongPoll, Lifetime: ctx, Logger: logger,
		AllowPrivateForOwner: r.allowPrivateEndpoints,
	}
	notifications := &notify.Service{
		Agents: store, Channels: store, Notifications: store, WebPush: store, Origin: r.origin.String,
		VAPIDPublicKey: r.pinSettings.vapidPublicKey, VAPIDPrivateKey: r.pinSettings.vapidPrivateKey,
		VAPIDSubject:         r.pinSettings.vapidSubject,
		AllowPrivateForOwner: r.allowPrivateEndpoints,
	}
	schedules := &schedule.Service{
		Agents: store, Schedules: store, Runs: store, Runner: runs, Artifacts: runs, Notifier: scheduleNotifier{notifications},
		Lifetime: ctx, Logger: logger,
	}
	notifications.OnSilence = func(ctx context.Context, notice pinagent.Notification) error {
		if notice.ScheduleRunID == "" {
			return nil
		}
		return schedules.MarkRunSilenced(ctx, notice.OwnerID, notice.ScheduleRunID, notice.Body)
	}
	r.plugins = PinAgentPluginToolSource{
		pinAgents: store, a2a: agents, webhooks: hooks, schedules: schedules, notifications: notifications,
	}
	return &rest.PinAgentServices{
		Agents: pinagent.Service{Store: store, NewID: newUUIDString}, A2A: agents, Webhooks: hooks,
		Schedules: schedules, Notifications: notifications, ChatOps: chat,
	}
}

type scheduleNotifier struct{ notifications *notify.Service }

func (n scheduleNotifier) NotifyScheduleOutcome(ctx context.Context, outcome schedule.ScheduleOutcome) error {
	return n.notifications.NotifyScheduleOutcome(ctx, notify.ScheduleOutcomeInput(outcome))
}

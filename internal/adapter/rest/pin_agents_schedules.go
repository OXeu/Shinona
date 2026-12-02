package rest

import (
	"cmp"
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/adapter/schedule"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/pinagent"
)

func (r *handler) registerScheduleRoutes(api *gin.RouterGroup) {
	api.GET("/pin-agents/:id/schedules", endpoint(http.StatusOK, false, r.listSchedules))
	api.POST("/pin-agents/:id/schedules", endpoint(http.StatusCreated, true, r.createSchedule))
	api.PATCH("/pin-agents/:id/schedules/:scheduleId", endpoint(http.StatusOK, true, r.updateSchedule))
	api.POST("/pin-agents/:id/schedules/:scheduleId/toggle", endpoint(http.StatusOK, true, r.toggleSchedule))
	api.POST("/pin-agents/:id/schedules/:scheduleId/run", endpoint(http.StatusAccepted, false, r.runSchedule))
	api.GET("/pin-agents/:id/schedules/:scheduleId/runs", endpoint(http.StatusOK, false, r.listScheduleRuns))
	api.DELETE("/pin-agents/:id/schedules/:scheduleId", command(false, r.deleteSchedule))
}

type schedulesResponse struct {
	Schedules []pinagent.Schedule `json:"schedules"`
}

type scheduleResponse struct {
	Schedule pinagent.Schedule `json:"schedule"`
}

type scheduleRunResponse struct {
	Run pinagent.ScheduleRun `json:"run"`
}

type scheduleRunsResponse struct {
	Runs []pinagent.ScheduleRun `json:"runs"`
}

type scheduleResourceID struct {
	resourceID
	ScheduleID string `uri:"scheduleId" json:"-"`
}

// Keep the camelCase REST fields separate from the schedule tool's input.
type scheduleInput struct {
	Name           *string    `json:"name"`
	Prompt         *string    `json:"prompt"`
	Kind           *string    `json:"kind"`
	CronExpr       *string    `json:"cronExpr"`
	Timezone       *string    `json:"timezone"`
	RunAt          *time.Time `json:"runAt"`
	DelaySeconds   *int64     `json:"delaySeconds"`
	SessionMode    *string    `json:"sessionMode"`
	OverlapPolicy  *string    `json:"overlapPolicy"`
	TimeoutSeconds *int64     `json:"timeoutSeconds"`
	MaxRuns        *int64     `json:"maxRuns"`
	NotifyMode     *string    `json:"notifyMode"`
	NotifyChannels *[]string  `json:"notifyChannels"`
}

func (r *handler) listSchedules(ctx context.Context, args resourceID) (schedulesResponse, error) {
	owner := auth.CurrentUser(ctx).ID
	if _, err := r.pinAgents.Agents.Get(ctx, owner, args.ID); err != nil {
		return schedulesResponse{}, r.apiError(err)
	}
	items, err := r.pinAgents.Schedules.List(ctx, owner, args.ID)
	return schedulesResponse{Schedules: nonNilSlice(items)}, r.apiError(err)
}

func (r *handler) createSchedule(ctx context.Context, args struct {
	resourceID
	scheduleInput
}) (scheduleResponse, error) {
	input := schedule.CreateInput{
		Name: stringValue(args.Name), Prompt: stringValue(args.Prompt), Kind: stringValue(args.Kind),
		CronExpr: stringValue(args.CronExpr), Timezone: stringValue(args.Timezone), RunAt: args.RunAt, DelaySeconds: args.DelaySeconds,
		SessionMode: stringValue(args.SessionMode), OverlapPolicy: stringValue(args.OverlapPolicy),
		TimeoutSeconds: args.TimeoutSeconds, MaxRuns: args.MaxRuns, NotifyMode: stringValue(args.NotifyMode),
	}
	if args.NotifyChannels != nil {
		input.NotifyChannels = *args.NotifyChannels
	}
	item, err := r.pinAgents.Schedules.Create(ctx, auth.CurrentUser(ctx).ID, args.ID, input)
	return scheduleResponse{Schedule: item}, r.apiError(err)
}

func (r *handler) updateSchedule(ctx context.Context, args struct {
	scheduleResourceID
	scheduleInput
}) (scheduleResponse, error) {
	item, err := r.pinAgents.Schedules.Update(ctx, auth.CurrentUser(ctx).ID, args.ID, args.ScheduleID, schedule.UpdateInput{
		Name: args.Name, Prompt: args.Prompt, Kind: args.Kind, CronExpr: args.CronExpr, Timezone: args.Timezone, RunAt: args.RunAt,
		DelaySeconds: args.DelaySeconds, SessionMode: args.SessionMode, OverlapPolicy: args.OverlapPolicy,
		TimeoutSeconds: args.TimeoutSeconds, MaxRuns: args.MaxRuns, NotifyMode: args.NotifyMode, NotifyChannels: args.NotifyChannels,
	})
	return scheduleResponse{Schedule: item}, r.apiError(err)
}

func (r *handler) toggleSchedule(ctx context.Context, args struct {
	scheduleResourceID
	Enabled *bool `json:"enabled"`
}) (scheduleResponse, error) {
	if args.Enabled == nil {
		return scheduleResponse{}, r.apiError(pinagent.ErrInvalid)
	}
	item, err := r.pinAgents.Schedules.SetEnabled(ctx, auth.CurrentUser(ctx).ID, args.ID, args.ScheduleID, *args.Enabled)
	return scheduleResponse{Schedule: item}, r.apiError(err)
}

func (r *handler) runSchedule(ctx context.Context, args scheduleResourceID) (scheduleRunResponse, error) {
	item, err := r.pinAgents.Schedules.RunNow(ctx, auth.CurrentUser(ctx).ID, args.ID, args.ScheduleID)
	return scheduleRunResponse{Run: item}, r.apiError(err)
}

func (r *handler) listScheduleRuns(ctx context.Context, args struct {
	scheduleResourceID
	Limit int `form:"limit" binding:"omitempty,min=1"`
}) (scheduleRunsResponse, error) {
	items, err := r.pinAgents.Schedules.ListRuns(ctx, auth.CurrentUser(ctx).ID, args.ID, args.ScheduleID, cmp.Or(args.Limit, 50))
	return scheduleRunsResponse{Runs: nonNilSlice(items)}, r.apiError(err)
}

func (r *handler) deleteSchedule(ctx context.Context, args scheduleResourceID) error {
	return r.apiError(r.pinAgents.Schedules.Delete(ctx, auth.CurrentUser(ctx).ID, args.ID, args.ScheduleID))
}

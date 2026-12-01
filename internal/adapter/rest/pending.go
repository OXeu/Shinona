package rest

import (
	"context"

	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/run"
)

type pendingDraftResponse struct {
	Prompt string      `json:"prompt"`
	Images []run.Image `json:"images"`
}

func (r *handler) takeSteering(ctx context.Context, args struct {
	SessionID  string `uri:"id" json:"-"`
	RunID      string `uri:"turnId" json:"-"`
	SteeringID string `uri:"steeringId" json:"-"`
}) (pendingDraftResponse, error) {
	draft, err := r.service.TakeSteering(ctx, auth.CurrentUser(ctx).ID, args.SessionID, args.RunID, args.SteeringID)
	return pendingDraftResponse{Prompt: draft.Prompt, Images: []run.Image{}}, r.apiError(err)
}

func (r *handler) takeQueued(ctx context.Context, args struct {
	SessionID string `uri:"id" json:"-"`
	TurnID    string `uri:"turnId" json:"-"`
}) (pendingDraftResponse, error) {
	draft, err := r.service.TakeQueued(ctx, auth.CurrentUser(ctx).ID, args.SessionID, args.TurnID)
	return pendingDraftResponse{Prompt: draft.Prompt, Images: append([]run.Image{}, draft.Images...)}, r.apiError(err)
}

func (r *handler) queueSteering(ctx context.Context, args struct {
	SessionID  string `uri:"id" json:"-"`
	RunID      string `uri:"turnId" json:"-"`
	SteeringID string `uri:"steeringId" json:"-"`
	Options    *payloadInput
}) error {
	owner := auth.CurrentUser(ctx).ID
	defaults, err := r.pinAgentOptions(ctx, owner, args.SessionID)
	if err != nil {
		return r.apiError(err)
	}
	options := args.Options.payload(defaults).Options
	err = r.service.QueueSteering(ctx, owner, args.SessionID, args.RunID, args.SteeringID, options)
	return r.apiError(err)
}

func (r *handler) steerQueued(ctx context.Context, args struct {
	SessionID string `uri:"id" json:"-"`
	TurnID    string `uri:"turnId" json:"-"`
	RunID     string
}) error {
	err := r.service.SteerQueued(ctx, auth.CurrentUser(ctx).ID, args.SessionID, args.TurnID, args.RunID)
	return r.apiError(err)
}

package chatops

import (
	"cmp"
	"context"
	"errors"
	"strings"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

func (s *Service) handleInbound(ctx context.Context, ch pinagent.ChatOpsChannel, msg InboundMessage) error {
	permission, allowed := Authorize(ch, msg)
	if !allowed {
		return nil
	}
	if !s.admitTurn() {
		return context.Canceled
	}
	defer s.watchers.Done()

	agent, err := s.Agents.GetPinAgent(ctx, ch.OwnerID, ch.PinAgentID)
	if err != nil {
		return err
	}
	options := agent.RunOptions()
	options.Permission = permission
	system := run.SystemMessage{Kind: "chatops", Source: ch.Provider, Title: ch.Name, Caller: msg.SenderID}
	turn, err := s.Runner.SubmitSystem(ctx, ch.OwnerID, agent.SessionID, msg.Text, system, options)
	if err != nil {
		return err
	}
	s.watchers.Go(func() {
		s.replyWhenFinished(s.lifetime(), ch, msg, agent.SessionID, turn)
	})
	return nil
}

func (s *Service) replyWhenFinished(ctx context.Context, ch pinagent.ChatOpsChannel, msg InboundMessage, sessionID string,
	turn run.Run,
) {
	if !turn.Status.Completed() {
		completed, err := s.Runner.WaitRun(ctx, ch.OwnerID, sessionID, turn.ID)
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				s.logger().WarnContext(ctx, "wait for ChatOps turn", "channel_id", ch.ID, "run_id", turn.ID, "error", err)
			}
			return
		}
		turn = completed
	}
	if err := s.reply(ctx, ch, msg, replyText(turn)); err != nil && ctx.Err() == nil {
		s.logger().WarnContext(ctx, "deliver ChatOps reply", "channel_id", ch.ID, "run_id", turn.ID, "error", err)
	}
}

func replyText(turn run.Run) string {
	switch turn.Status {
	case run.Failed:
		return "The turn failed."
	case run.Stopped:
		return "The turn was stopped."
	default:
		return cmp.Or(strings.TrimSpace(turn.Output), "The turn completed.")
	}
}

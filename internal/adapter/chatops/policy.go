package chatops

import (
	"slices"
	"strings"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

type InboundMessage struct {
	Text      string
	SenderID  string
	ChatID    string
	MessageID string
	IsDirect  bool
}

// Authorize checks the channel's allowlists and resolves the turn's sandbox permission.
func Authorize(ch pinagent.ChatOpsChannel, msg InboundMessage) (permission string, allowed bool) {
	if !ch.Enabled || strings.TrimSpace(msg.Text) == "" || strings.TrimSpace(msg.SenderID) == "" {
		return "", false
	}
	if len(ch.AllowedUsers) == 0 && len(ch.AllowedChats) == 0 {
		return "", false
	}
	admin := slices.Contains(ch.AdminUsers, msg.SenderID)
	if len(ch.AllowedUsers) > 0 && !admin && !slices.Contains(ch.AllowedUsers, msg.SenderID) {
		return "", false
	}
	adminDM := msg.IsDirect && admin
	if len(ch.AllowedChats) > 0 && !adminDM && !slices.Contains(ch.AllowedChats, msg.ChatID) {
		return "", false
	}
	if adminDM || ch.PermissionOverride == run.Workspace {
		return run.Workspace, true
	}
	return run.ReadOnly, true
}

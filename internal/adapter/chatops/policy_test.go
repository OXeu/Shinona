package chatops

import (
	"testing"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

func TestAuthorize(t *testing.T) {
	for _, tt := range []struct {
		name     string
		users    []string
		chats    []string
		override string
		disabled bool
		msg      InboundMessage
		want     string
	}{
		{name: "both lists empty even for admin", msg: inboundForTest("admin", "dm", true)},
		{name: "user only allow", users: []string{"user"}, msg: inboundForTest("user", "group", false), want: run.ReadOnly},
		{name: "user only deny", users: []string{"user"}, msg: inboundForTest("guest", "group", false)},
		{name: "chat only allow", chats: []string{"group"}, msg: inboundForTest("user", "group", false), want: run.ReadOnly},
		{name: "chat only deny", chats: []string{"group"}, msg: inboundForTest("user", "other", false)},
		{name: "both match", users: []string{"user"}, chats: []string{"group"}, msg: inboundForTest("user", "group", false),
			want: run.ReadOnly},
		{name: "chat matches but user does not", users: []string{"user"}, chats: []string{"group"},
			msg: inboundForTest("guest", "group", false)},
		{name: "user matches but chat does not", users: []string{"user"}, chats: []string{"group"},
			msg: inboundForTest("user", "dm", true)},
		{name: "admin group read only", users: []string{"user"}, chats: []string{"group"}, override: run.ReadOnly,
			msg: inboundForTest("admin", "group", false), want: run.ReadOnly},
		{name: "admin group cannot bypass chat list", users: []string{"user"}, chats: []string{"group"},
			msg: inboundForTest("admin", "other", false)},
		{name: "admin DM can bypass both lists", users: []string{"user"}, chats: []string{"group"}, override: run.ReadOnly,
			msg: inboundForTest("admin", "dm", true), want: run.Workspace},
		{name: "regular DM stays read only", users: []string{"user"}, override: run.ReadOnly,
			msg: inboundForTest("user", "dm", true), want: run.ReadOnly},
		{name: "group with workspace override", chats: []string{"group"}, override: run.Workspace,
			msg: inboundForTest("user", "group", false), want: run.Workspace},
		{name: "unknown override uses read only", chats: []string{"group"}, override: "FULL_ACCESS",
			msg: inboundForTest("user", "group", false), want: run.ReadOnly},
		{name: "disabled", users: []string{"admin"}, disabled: true, msg: inboundForTest("admin", "dm", true)},
		{name: "blank text", users: []string{"user"}, msg: InboundMessage{SenderID: "user", ChatID: "group", Text: " \n"}},
		{name: "blank sender", chats: []string{"group"}, msg: inboundForTest("", "group", false)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ch := pinagent.ChatOpsChannel{
				Enabled: !tt.disabled, AllowedUsers: tt.users, AllowedChats: tt.chats, AdminUsers: []string{"admin"},
				PermissionOverride: tt.override,
			}
			permission, allowed := Authorize(ch, tt.msg)
			if permission != tt.want || allowed != (tt.want != "") {
				t.Fatalf("Authorize() = (%q, %t), want (%q, %t)", permission, allowed, tt.want, tt.want != "")
			}
		})
	}
}

func inboundForTest(sender, chat string, direct bool) InboundMessage {
	return InboundMessage{ChatID: chat, SenderID: sender, IsDirect: direct, Text: "run"}
}

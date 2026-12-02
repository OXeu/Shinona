package chatops

import (
	"cmp"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

const (
	telegram = "telegram"
	feishu   = "feishu"
	slack    = "slack"
	webhook  = "webhook"
	longPoll = "long_poll"
)

type CreateInput struct {
	Name               string   `json:"name"`
	Provider           string   `json:"provider"`
	TransportMode      string   `json:"transportMode"`
	BotToken           string   `json:"botToken"`
	SigningSecret      string   `json:"signingSecret"`
	AppID              string   `json:"appId"`
	AllowedUsers       []string `json:"allowedUsers"`
	AllowedChats       []string `json:"allowedChats"`
	AdminUsers         []string `json:"adminUsers"`
	PermissionOverride string   `json:"permissionOverride"`
	Enabled            *bool    `json:"enabled"`
}

type UpdateInput struct {
	Name               *string   `json:"name"`
	Provider           *string   `json:"provider"`
	TransportMode      *string   `json:"transportMode"`
	BotToken           *string   `json:"botToken"`
	SigningSecret      *string   `json:"signingSecret"`
	ClearSigningSecret bool      `json:"clearSigningSecret"`
	AppID              *string   `json:"appId"`
	AllowedUsers       *[]string `json:"allowedUsers"`
	AllowedChats       *[]string `json:"allowedChats"`
	AdminUsers         *[]string `json:"adminUsers"`
	PermissionOverride *string   `json:"permissionOverride"`
	Enabled            *bool     `json:"enabled"`
}

type IssuedChannel struct {
	Channel     pinagent.ChatOpsChannel `json:"channel"`
	CallbackURL string                  `json:"callbackUrl"`
}

func (input CreateInput) patch() UpdateInput {
	return UpdateInput{
		Name: &input.Name, Provider: &input.Provider, TransportMode: &input.TransportMode,
		BotToken: &input.BotToken, SigningSecret: &input.SigningSecret, AppID: &input.AppID,
		AllowedUsers: &input.AllowedUsers, AllowedChats: &input.AllowedChats, AdminUsers: &input.AdminUsers,
		PermissionOverride: &input.PermissionOverride, Enabled: input.Enabled,
	}
}

func configure(ch *pinagent.ChatOpsChannel, input UpdateInput) error {
	previous := *ch
	ch.Name = updatedString(ch.Name, input.Name)
	ch.Provider = updatedString(ch.Provider, input.Provider)
	ch.TransportMode = cmp.Or(updatedString(ch.TransportMode, input.TransportMode), webhook)
	ch.PermissionOverride = cmp.Or(updatedString(ch.PermissionOverride, input.PermissionOverride), run.ReadOnly)
	ch.BotToken = updatedString(ch.BotToken, input.BotToken)
	ch.SigningSecret = updatedString(ch.SigningSecret, input.SigningSecret)
	ch.AppID = updatedString(ch.AppID, input.AppID)
	if input.ClearSigningSecret {
		ch.SigningSecret = ""
	}
	if input.Enabled != nil {
		ch.Enabled = *input.Enabled
	}
	if err := validate(*ch); err != nil {
		return err
	}
	ch.AllowedUsers = updatedWhitelist(ch.AllowedUsers, input.AllowedUsers)
	ch.AllowedChats = updatedWhitelist(ch.AllowedChats, input.AllowedChats)
	ch.AdminUsers = updatedWhitelist(ch.AdminUsers, input.AdminUsers)
	ch.HasBotToken = ch.BotToken != ""
	ch.HasSigningSecret = ch.SigningSecret != ""
	if ch.Provider != previous.Provider || ch.BotToken != previous.BotToken {
		ch.PollOffset = 0
	}
	return nil
}

func validate(ch pinagent.ChatOpsChannel) error {
	switch {
	case ch.Name == "" || utf8.RuneCountInString(ch.Name) > 191:
		return invalid("name must have 1 to 191 characters")
	case ch.Provider != telegram && ch.Provider != feishu && ch.Provider != slack:
		return invalid("provider must be telegram, feishu, or slack")
	case ch.TransportMode != webhook && (ch.TransportMode != longPoll || ch.Provider != telegram):
		return invalid("transport must be webhook, or long_poll for Telegram")
	case ch.PermissionOverride != run.ReadOnly && ch.PermissionOverride != run.Workspace:
		return invalid("permission override must be READ_ONLY or WORKSPACE")
	case ch.BotToken == "":
		return invalid("bot token is required")
	case ch.Provider == feishu && ch.AppID == "":
		return invalid("app ID is required for Feishu")
	}
	return nil
}

func invalid(detail string) error {
	return fmt.Errorf("%w: %s", pinagent.ErrInvalid, detail)
}

func updatedString(current string, next *string) string {
	if next == nil {
		return current
	}
	return strings.TrimSpace(*next)
}

func updatedWhitelist(current []string, next *[]string) []string {
	if next == nil {
		return current
	}
	clean := make([]string, 0, len(*next))
	seen := make(map[string]bool, len(*next))
	for _, entry := range *next {
		id := strings.TrimSpace(entry)
		if id != "" && !seen[id] {
			clean = append(clean, id)
			seen[id] = true
		}
	}
	return clean
}

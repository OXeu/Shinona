package sqlstore

import (
	"context"
	"time"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/pinagent"
)

var _ pinagent.ChatOpsStore = (*PinAgentStore)(nil)

type chatOpsChannelRow struct {
	ID                 string `gorm:"primaryKey"`
	OwnerID            string
	PinAgentID         string
	Name               string
	Provider           string
	TransportMode      string
	TokenHash          string
	BotToken           string
	HasBotToken        bool `gorm:"-"`
	SigningSecret      string
	HasSigningSecret   bool `gorm:"-"`
	AppID              string
	AllowedUsers       []string `gorm:"serializer:json"`
	AllowedChats       []string `gorm:"serializer:json"`
	AdminUsers         []string `gorm:"serializer:json"`
	PermissionOverride string
	Enabled            bool
	PollOffset         int64
	LastError          string
	LastMessageAt      *time.Time
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

func (chatOpsChannelRow) TableName() string { return "pin_agent_chatops_channels" }

func (record chatOpsChannelRow) channel() pinagent.ChatOpsChannel {
	channel := pinagent.ChatOpsChannel(record)
	channel.HasBotToken = channel.BotToken != ""
	channel.HasSigningSecret = channel.SigningSecret != ""
	return channel
}

func (r *PinAgentStore) chatOpsRecord(channel pinagent.ChatOpsChannel) chatOpsChannelRow {
	record := chatOpsChannelRow(channel)
	record.AllowedUsers = append([]string{}, channel.AllowedUsers...)
	record.AllowedChats = append([]string{}, channel.AllowedChats...)
	record.AdminUsers = append([]string{}, channel.AdminUsers...)
	record.LastMessageAt = r.automationTimePtr(record.LastMessageAt)
	return record
}

func (r *PinAgentStore) ListChatOpsChannels(ctx context.Context, ownerID, pinAgentID string) ([]pinagent.ChatOpsChannel, error) {
	query := r.read.WithContext(ctx).Where("owner_id = ? AND pin_agent_id = ?", ownerID, pinAgentID)
	return listChatOpsChannels(query.Order("created_at DESC, id DESC"))
}

func (r *PinAgentStore) ListEnabledLongPollChatOps(ctx context.Context) ([]pinagent.ChatOpsChannel, error) {
	query := r.read.WithContext(ctx).Where("enabled = ? AND transport_mode = ?", true, "long_poll")
	return listChatOpsChannels(query.Order("id"))
}

func listChatOpsChannels(query *gorm.DB) ([]pinagent.ChatOpsChannel, error) {
	var records []chatOpsChannelRow
	if err := query.Find(&records).Error; err != nil {
		return nil, err
	}
	channels := make([]pinagent.ChatOpsChannel, len(records))
	for i, record := range records {
		channels[i] = record.channel()
	}
	return channels, nil
}

func (r *PinAgentStore) GetChatOpsChannel(ctx context.Context, ownerID, id string) (pinagent.ChatOpsChannel, error) {
	record, err := readPinRecord[chatOpsChannelRow](pinScope(r.read.WithContext(ctx), ownerID, id))
	return record.channel(), err
}

func (r *PinAgentStore) GetChatOpsChannelByTokenHash(ctx context.Context, tokenHash string) (pinagent.ChatOpsChannel, error) {
	record, err := readPinRecord[chatOpsChannelRow](r.read.WithContext(ctx).Where("token_hash = ?", tokenHash))
	return record.channel(), err
}

func (r *PinAgentStore) CreateChatOpsChannel(ctx context.Context, ch pinagent.ChatOpsChannel) (pinagent.ChatOpsChannel, error) {
	if ch.ID == "" || ch.OwnerID == "" || ch.PinAgentID == "" || ch.TokenHash == "" || !validPinAgentName(ch.Name) {
		return pinagent.ChatOpsChannel{}, pinagent.ErrInvalid
	}
	record := r.chatOpsRecord(ch)
	now := r.automationTime(time.Now())
	record.CreatedAt, record.UpdatedAt = now, now
	if err := r.db.WithContext(ctx).Create(&record).Error; err != nil {
		return pinagent.ChatOpsChannel{}, pinWriteError(r.db, err)
	}
	return record.channel(), nil
}

func (r *PinAgentStore) UpdateChatOpsChannel(ctx context.Context, ch pinagent.ChatOpsChannel) (pinagent.ChatOpsChannel, error) {
	if !validPinAgentName(ch.Name) {
		return pinagent.ChatOpsChannel{}, pinagent.ErrInvalid
	}
	record := r.chatOpsRecord(ch)
	var updated chatOpsChannelRow
	err := r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		query := func() *gorm.DB { return pinScope(tx, ch.OwnerID, ch.ID) }
		record.UpdatedAt = r.automationTime(time.Now())
		err := query().Model(&chatOpsChannelRow{}).Select("*").
			Omit("id", "owner_id", "pin_agent_id", "token_hash", "created_at").UpdateColumns(&record).Error
		if err != nil {
			return err
		}
		updated, err = readPinRecord[chatOpsChannelRow](query())
		return err
	})
	if err != nil {
		return pinagent.ChatOpsChannel{}, pinWriteError(r.db, err)
	}
	return updated.channel(), nil
}

func (r *PinAgentStore) RotateChatOpsToken(ctx context.Context, ownerID, id, tokenHash string) (pinagent.ChatOpsChannel, error) {
	if tokenHash == "" {
		return pinagent.ChatOpsChannel{}, pinagent.ErrInvalid
	}
	record, err := updatePinRecord[chatOpsChannelRow](ctx, r.pools, ownerID, id, map[string]any{"token_hash": tokenHash})
	return record.channel(), err
}

func (r *PinAgentStore) DeleteChatOpsChannel(ctx context.Context, ownerID, id string) error {
	return pinDeleteResult(pinScope(r.db.WithContext(ctx), ownerID, id).Delete(&chatOpsChannelRow{}))
}

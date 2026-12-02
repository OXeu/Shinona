package sqlstore

import (
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/OXeu/shinona/internal/pinagent"
)

var (
	_ pinagent.NotificationChannelStore = (*PinAgentStore)(nil)
	_ pinagent.NotificationStore        = (*PinAgentStore)(nil)
)

type notificationChannelRow struct {
	ID         string `gorm:"primaryKey"`
	OwnerID    string
	Name       string
	Kind       string
	Endpoint   string
	Secret     string
	HasSecret  bool `gorm:"-"`
	Target     string
	Enabled    bool
	LastError  string
	LastSentAt *time.Time
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

func (notificationChannelRow) TableName() string { return "notification_channels" }

func (record notificationChannelRow) channel() pinagent.NotificationChannel {
	channel := pinagent.NotificationChannel(record)
	channel.HasSecret = channel.Secret != ""
	return channel
}

func (r *PinAgentStore) ListNotificationChannels(ctx context.Context, ownerID string) ([]pinagent.NotificationChannel, error) {
	var records []notificationChannelRow
	err := r.read.WithContext(ctx).Where("owner_id = ?", ownerID).Order("name").Find(&records).Error
	if err != nil {
		return nil, err
	}
	channels := make([]pinagent.NotificationChannel, len(records))
	for i, record := range records {
		channels[i] = record.channel()
	}
	return channels, nil
}

func (r *PinAgentStore) GetNotificationChannel(ctx context.Context, ownerID, id string) (pinagent.NotificationChannel, error) {
	record, err := readPinRecord[notificationChannelRow](pinScope(r.read.WithContext(ctx), ownerID, id))
	return record.channel(), err
}

func (r *PinAgentStore) GetNotificationChannelByName(ctx context.Context, ownerID, name string) (pinagent.NotificationChannel, error) {
	record, err := readPinRecord[notificationChannelRow](r.read.WithContext(ctx).Where("owner_id = ? AND name = ?", ownerID, name))
	return record.channel(), err
}

func (r *PinAgentStore) CreateNotificationChannel(ctx context.Context, channel pinagent.NotificationChannel,
) (pinagent.NotificationChannel, error) {
	if channel.ID == "" || channel.OwnerID == "" || !validPinAgentName(channel.Name) {
		return pinagent.NotificationChannel{}, pinagent.ErrInvalid
	}
	now := r.automationTime(time.Now())
	record := notificationChannelRow(channel)
	record.CreatedAt, record.UpdatedAt = now, now
	record.LastSentAt = r.automationTimePtr(record.LastSentAt)
	if err := r.db.WithContext(ctx).Create(&record).Error; err != nil {
		return pinagent.NotificationChannel{}, pinWriteError(r.db, err)
	}
	return record.channel(), nil
}

func (r *PinAgentStore) UpdateNotificationChannel(ctx context.Context, channel pinagent.NotificationChannel,
) (pinagent.NotificationChannel, error) {
	if !validPinAgentName(channel.Name) {
		return pinagent.NotificationChannel{}, pinagent.ErrInvalid
	}
	record, err := updatePinRecord[notificationChannelRow](ctx, r.pools, channel.OwnerID, channel.ID, map[string]any{
		"name": channel.Name, "kind": channel.Kind, "endpoint": channel.Endpoint, "secret": channel.Secret,
		"target": channel.Target, "enabled": channel.Enabled, "last_error": channel.LastError,
		"last_sent_at": r.automationTimePtr(channel.LastSentAt),
	})
	return record.channel(), err
}

func (r *PinAgentStore) DeleteNotificationChannel(ctx context.Context, ownerID, id string) error {
	return pinDeleteResult(pinScope(r.db.WithContext(ctx), ownerID, id).Delete(&notificationChannelRow{}))
}

type notificationRow struct {
	ID             string `gorm:"primaryKey"`
	OwnerID        string
	PinAgentID     *string
	SessionID      *string
	ScheduleID     *string
	ScheduleRunID  *string
	Severity       string
	Title          string
	Body           string
	Source         string
	Channels       []string `gorm:"serializer:json"`
	DeliveryStatus string
	Silenced       bool
	ReadAt         *time.Time
	CreatedAt      time.Time
}

func (notificationRow) TableName() string { return "notifications" }

func notificationLink(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func (record notificationRow) notification() pinagent.Notification {
	return pinagent.Notification{
		ID: record.ID, OwnerID: record.OwnerID,
		PinAgentID: notificationLinkID(record.PinAgentID), SessionID: notificationLinkID(record.SessionID),
		ScheduleID: notificationLinkID(record.ScheduleID), ScheduleRunID: notificationLinkID(record.ScheduleRunID),
		Severity: record.Severity, Title: record.Title, Body: record.Body, Source: record.Source,
		Channels: record.Channels, DeliveryStatus: record.DeliveryStatus, Silenced: record.Silenced,
		ReadAt: record.ReadAt, CreatedAt: record.CreatedAt,
	}
}

func notificationLinkID(link *string) string {
	if link == nil {
		return ""
	}
	return *link
}

func (r *PinAgentStore) CreateNotification(ctx context.Context, item pinagent.Notification) (pinagent.Notification, error) {
	if item.ID == "" || item.OwnerID == "" {
		return pinagent.Notification{}, pinagent.ErrInvalid
	}
	record := notificationRow{
		ID: item.ID, OwnerID: item.OwnerID, PinAgentID: notificationLink(item.PinAgentID), SessionID: notificationLink(item.SessionID),
		ScheduleID: notificationLink(item.ScheduleID), ScheduleRunID: notificationLink(item.ScheduleRunID),
		Severity: item.Severity, Title: item.Title, Body: item.Body, Source: item.Source,
		Channels: append([]string{}, item.Channels...), DeliveryStatus: item.DeliveryStatus, Silenced: item.Silenced,
		ReadAt: r.automationTimePtr(item.ReadAt), CreatedAt: r.automationTime(time.Now()),
	}
	if err := r.db.WithContext(ctx).Create(&record).Error; err != nil {
		return pinagent.Notification{}, pinWriteError(r.db, err)
	}
	return record.notification(), nil
}

func (r *PinAgentStore) ListNotifications(ctx context.Context, ownerID string, unreadOnly bool, limit int,
) ([]pinagent.Notification, error) {
	query := r.read.WithContext(ctx).Where("owner_id = ?", ownerID).Order("created_at DESC, id DESC")
	if unreadOnly {
		query = query.Where("read_at IS NULL")
	}
	if limit > 0 {
		query = query.Limit(limit)
	}
	var records []notificationRow
	if err := query.Find(&records).Error; err != nil {
		return nil, err
	}
	notifications := make([]pinagent.Notification, len(records))
	for i, record := range records {
		notifications[i] = record.notification()
	}
	return notifications, nil
}

func (r *PinAgentStore) CountUnreadNotifications(ctx context.Context, ownerID string) (int64, error) {
	var count int64
	err := r.read.WithContext(ctx).Model(&notificationRow{}).Where("owner_id = ? AND read_at IS NULL", ownerID).Count(&count).Error
	return count, err
}

func (r *PinAgentStore) MarkNotificationRead(ctx context.Context, ownerID, id string, readAt time.Time) error {
	query := func() *gorm.DB { return pinScope(r.db.WithContext(ctx).Model(&notificationRow{}), ownerID, id) }
	result := query().Where("read_at IS NULL").UpdateColumn("read_at", r.automationTime(readAt))
	if result.Error != nil || result.RowsAffected != 0 {
		return result.Error
	}
	// A repeated mark succeeds without changing the original read time.
	return pinRecordError(query().Select("id").Take(&notificationRow{}).Error)
}

func (r *PinAgentStore) MarkAllNotificationsRead(ctx context.Context, ownerID string, readAt time.Time) error {
	return r.db.WithContext(ctx).Model(&notificationRow{}).Where("owner_id = ? AND read_at IS NULL", ownerID).
		UpdateColumn("read_at", r.automationTime(readAt)).Error
}

func (r *PinAgentStore) DeleteNotification(ctx context.Context, ownerID, id string) error {
	return pinDeleteResult(pinScope(r.db.WithContext(ctx), ownerID, id).Delete(&notificationRow{}))
}

type notificationPreferencesRow pinagent.NotificationPreferences

func (notificationPreferencesRow) TableName() string { return "notification_preferences" }

func (r *PinAgentStore) GetNotificationPreferences(ctx context.Context, ownerID string) (pinagent.NotificationPreferences, error) {
	record, err := readPinRecord[notificationPreferencesRow](r.read.WithContext(ctx).Where("owner_id = ?", ownerID))
	return pinagent.NotificationPreferences(record), err
}

func (r *PinAgentStore) SaveNotificationPreferences(ctx context.Context, prefs pinagent.NotificationPreferences,
) (pinagent.NotificationPreferences, error) {
	if prefs.OwnerID == "" {
		return pinagent.NotificationPreferences{}, pinagent.ErrInvalid
	}
	record := notificationPreferencesRow(prefs)
	record.UpdatedAt = r.automationTime(time.Now())
	err := r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "owner_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"quiet_hours_enabled", "quiet_start", "quiet_end", "timezone", "min_external_severity", "updated_at",
		}),
	}).Create(&record).Error
	if err != nil {
		return pinagent.NotificationPreferences{}, pinWriteError(r.db, err)
	}
	return pinagent.NotificationPreferences(record), nil
}

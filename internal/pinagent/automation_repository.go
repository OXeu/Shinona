package pinagent

import (
	"context"
	"time"
)

type ScheduleStore interface {
	ListSchedules(ctx context.Context, ownerID, pinAgentID string) ([]Schedule, error)
	GetSchedule(ctx context.Context, ownerID, id string) (Schedule, error)
	CreateSchedule(ctx context.Context, schedule Schedule) (Schedule, error)
	// UpdateSchedule preserves the run count and last run time recorded by claims.
	UpdateSchedule(ctx context.Context, schedule Schedule) (Schedule, error)
	DeleteSchedule(ctx context.Context, ownerID, id string) error
	ListDueSchedules(ctx context.Context, now time.Time, limit int) ([]Schedule, error)
	// ClaimScheduleRun advances a matching due occurrence to a later time.
	// A nil nextRunAt ends the schedule's recurrence.
	ClaimScheduleRun(ctx context.Context, ownerID, id string, expectedNextRunAt time.Time, nextRunAt *time.Time,
		now time.Time) (Schedule, bool, error)
	// SweepExpiredSchedules disables expired schedules and clears their next run time, preserving their run history.
	SweepExpiredSchedules(ctx context.Context, now time.Time, limit int) ([]Schedule, error)
}

type ScheduleRunStore interface {
	CreateScheduleRun(ctx context.Context, run ScheduleRun) (ScheduleRun, error)
	UpdateScheduleRun(ctx context.Context, run ScheduleRun) (ScheduleRun, error)
	ListScheduleRuns(ctx context.Context, ownerID, scheduleID string, limit int) ([]ScheduleRun, error)
}

type NotificationChannelStore interface {
	ListNotificationChannels(ctx context.Context, ownerID string) ([]NotificationChannel, error)
	GetNotificationChannel(ctx context.Context, ownerID, id string) (NotificationChannel, error)
	GetNotificationChannelByName(ctx context.Context, ownerID, name string) (NotificationChannel, error)
	CreateNotificationChannel(ctx context.Context, ch NotificationChannel) (NotificationChannel, error)
	UpdateNotificationChannel(ctx context.Context, ch NotificationChannel) (NotificationChannel, error)
	DeleteNotificationChannel(ctx context.Context, ownerID, id string) error
}

type NotificationStore interface {
	CreateNotification(ctx context.Context, n Notification) (Notification, error)
	ListNotifications(ctx context.Context, ownerID string, unreadOnly bool, limit int) ([]Notification, error)
	CountUnreadNotifications(ctx context.Context, ownerID string) (int64, error)
	MarkNotificationRead(ctx context.Context, ownerID, id string, readAt time.Time) error
	MarkAllNotificationsRead(ctx context.Context, ownerID string, readAt time.Time) error
	DeleteNotification(ctx context.Context, ownerID, id string) error
	GetNotificationPreferences(ctx context.Context, ownerID string) (NotificationPreferences, error)
	SaveNotificationPreferences(ctx context.Context, prefs NotificationPreferences) (NotificationPreferences, error)
}

package sqlstore

import (
	"context"
	"encoding/json/v2"
	"time"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/pinagent"
)

var (
	_ pinagent.ScheduleStore    = (*PinAgentStore)(nil)
	_ pinagent.ScheduleRunStore = (*PinAgentStore)(nil)
)

type scheduleRow struct {
	ID             string `gorm:"primaryKey"`
	OwnerID        string
	PinAgentID     string
	Name           string
	Prompt         string
	Kind           string
	CronExpr       string
	Timezone       string
	RunAt          *time.Time
	SessionMode    string
	OverlapPolicy  string
	Enabled        bool
	TimeoutSeconds int64
	ExpiresAt      *time.Time
	MaxRuns        int64
	RunCount       int64
	NextRunAt      *time.Time
	LastRunAt      *time.Time
	LastStatus     string
	LastError      string
	NotifyMode     string
	NotifyChannels []string `gorm:"serializer:json"`
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (scheduleRow) TableName() string { return "pin_agent_schedules" }

type scheduleRunRow pinagent.ScheduleRun

func (scheduleRunRow) TableName() string { return "pin_agent_schedule_runs" }

func (r *PinAgentStore) ListSchedules(ctx context.Context, ownerID, pinAgentID string) ([]pinagent.Schedule, error) {
	return readSchedules(r.read.WithContext(ctx).Where("owner_id = ? AND pin_agent_id = ?", ownerID, pinAgentID).
		Order("created_at DESC, id DESC"))
}

func readSchedules(query *gorm.DB) ([]pinagent.Schedule, error) {
	var records []scheduleRow
	if err := query.Find(&records).Error; err != nil {
		return nil, err
	}
	schedules := make([]pinagent.Schedule, len(records))
	for i, record := range records {
		schedules[i] = pinagent.Schedule(record)
	}
	return schedules, nil
}

func (r *PinAgentStore) GetSchedule(ctx context.Context, ownerID, id string) (pinagent.Schedule, error) {
	record, err := readPinRecord[scheduleRow](pinScope(r.read.WithContext(ctx), ownerID, id))
	return pinagent.Schedule(record), err
}

func (r *PinAgentStore) CreateSchedule(ctx context.Context, schedule pinagent.Schedule) (pinagent.Schedule, error) {
	if schedule.ID == "" || schedule.OwnerID == "" || schedule.PinAgentID == "" || !validPinAgentName(schedule.Name) {
		return pinagent.Schedule{}, pinagent.ErrInvalid
	}
	now := r.automationTime(time.Now())
	record := scheduleRow(schedule)
	record.CreatedAt, record.UpdatedAt = now, now
	record.RunAt = r.automationTimePtr(record.RunAt)
	record.ExpiresAt = r.automationTimePtr(record.ExpiresAt)
	record.NextRunAt = r.automationTimePtr(record.NextRunAt)
	record.LastRunAt = r.automationTimePtr(record.LastRunAt)
	record.NotifyChannels = append([]string{}, schedule.NotifyChannels...)
	if err := r.db.WithContext(ctx).Create(&record).Error; err != nil {
		return pinagent.Schedule{}, pinWriteError(r.db, err)
	}
	return pinagent.Schedule(record), nil
}

func (r *PinAgentStore) UpdateSchedule(ctx context.Context, schedule pinagent.Schedule) (pinagent.Schedule, error) {
	if !validPinAgentName(schedule.Name) {
		return pinagent.Schedule{}, pinagent.ErrInvalid
	}
	channels, err := json.Marshal(schedule.NotifyChannels)
	if err != nil {
		return pinagent.Schedule{}, err
	}
	record, err := updatePinRecord[scheduleRow](ctx, r.pools, schedule.OwnerID, schedule.ID, map[string]any{
		"name": schedule.Name, "prompt": schedule.Prompt, "kind": schedule.Kind,
		"cron_expr": schedule.CronExpr, "timezone": schedule.Timezone, "run_at": r.automationTimePtr(schedule.RunAt),
		"session_mode": schedule.SessionMode, "overlap_policy": schedule.OverlapPolicy, "enabled": schedule.Enabled,
		"timeout_seconds": schedule.TimeoutSeconds, "expires_at": r.automationTimePtr(schedule.ExpiresAt), "max_runs": schedule.MaxRuns,
		"next_run_at": r.automationTimePtr(schedule.NextRunAt), "last_status": schedule.LastStatus, "last_error": schedule.LastError,
		"notify_mode": schedule.NotifyMode, "notify_channels": string(channels),
	})
	return pinagent.Schedule(record), err
}

func (r *PinAgentStore) DeleteSchedule(ctx context.Context, ownerID, id string) error {
	return pinDeleteResult(pinScope(r.db.WithContext(ctx), ownerID, id).Delete(&scheduleRow{}))
}

func dueSchedules(query *gorm.DB, now time.Time) *gorm.DB {
	return query.Where("enabled = ? AND next_run_at <= ?", true, now).
		Where("(max_runs = 0 OR run_count < max_runs) AND (expires_at IS NULL OR expires_at > ?)", now)
}

func (r *PinAgentStore) ListDueSchedules(ctx context.Context, now time.Time, limit int) ([]pinagent.Schedule, error) {
	if limit <= 0 {
		return nil, nil
	}
	return readSchedules(dueSchedules(r.read.WithContext(ctx), r.automationTime(now)).Order("next_run_at, id").Limit(limit))
}

func (r *PinAgentStore) ClaimScheduleRun(ctx context.Context, ownerID, id string, expectedNextRunAt time.Time,
	nextRunAt *time.Time, now time.Time,
) (pinagent.Schedule, bool, error) {
	now = r.automationTime(now)
	expectedNextRunAt = r.automationTime(expectedNextRunAt)
	nextRunAt = r.automationTimePtr(nextRunAt)
	if nextRunAt != nil && !nextRunAt.After(expectedNextRunAt) {
		return pinagent.Schedule{}, false, pinagent.ErrInvalid
	}
	var record scheduleRow
	var claimed bool
	err := r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		claimed = false
		result := dueSchedules(pinScope(tx.Model(&scheduleRow{}), ownerID, id), now).
			Where("next_run_at = ?", expectedNextRunAt).UpdateColumns(map[string]any{
			"run_count": gorm.Expr("run_count + 1"), "last_run_at": now, "next_run_at": nextRunAt, "updated_at": now,
		})
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		var err error
		record, err = readPinRecord[scheduleRow](pinScope(tx, ownerID, id))
		claimed = err == nil
		return err
	})
	if err != nil || !claimed {
		return pinagent.Schedule{}, false, err
	}
	return pinagent.Schedule(record), true, nil
}

func (r *PinAgentStore) SweepExpiredSchedules(ctx context.Context, now time.Time, limit int) ([]pinagent.Schedule, error) {
	if limit <= 0 {
		return nil, nil
	}
	now = r.automationTime(now)
	var expired []pinagent.Schedule
	err := r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		query := lockRows(tx.Where("enabled = ? AND expires_at <= ?", true, now)).Order("expires_at, id").Limit(limit)
		var err error
		expired, err = readSchedules(query)
		if err != nil || len(expired) == 0 {
			return err
		}
		ids := make([]string, len(expired))
		for i := range expired {
			expired[i].Enabled, expired[i].NextRunAt, expired[i].UpdatedAt = false, nil, now
			ids[i] = expired[i].ID
		}
		return tx.Model(&scheduleRow{}).Where("id IN ?", ids).
			UpdateColumns(map[string]any{"enabled": false, "next_run_at": nil, "updated_at": now}).Error
	})
	if err != nil {
		return nil, err
	}
	return expired, nil
}

func (r *PinAgentStore) CreateScheduleRun(ctx context.Context, item pinagent.ScheduleRun) (pinagent.ScheduleRun, error) {
	if item.ID == "" || item.OwnerID == "" || item.PinAgentID == "" || item.ScheduleID == "" {
		return pinagent.ScheduleRun{}, pinagent.ErrInvalid
	}
	record := scheduleRunRow(item)
	record.CreatedAt = r.automationTime(time.Now())
	record.StartedAt = r.automationTimePtr(record.StartedAt)
	record.FinishedAt = r.automationTimePtr(record.FinishedAt)
	if err := r.db.WithContext(ctx).Create(&record).Error; err != nil {
		return pinagent.ScheduleRun{}, pinWriteError(r.db, err)
	}
	return pinagent.ScheduleRun(record), nil
}

func (r *PinAgentStore) UpdateScheduleRun(ctx context.Context, item pinagent.ScheduleRun) (pinagent.ScheduleRun, error) {
	var updated scheduleRunRow
	err := r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		query := func() *gorm.DB { return pinScope(tx.Model(&scheduleRunRow{}), item.OwnerID, item.ID) }
		if err := lockRows(query()).Select("id").Take(&updated).Error; err != nil {
			return pinRecordError(err)
		}
		err := query().UpdateColumns(map[string]any{
			"session_id": item.SessionID, "run_id": item.RunID, "status": item.Status,
			"summary": item.Summary, "error_text": item.ErrorText,
			"started_at": r.automationTimePtr(item.StartedAt), "finished_at": r.automationTimePtr(item.FinishedAt),
		}).Error
		if err != nil {
			return err
		}
		updated, err = readPinRecord[scheduleRunRow](query())
		return err
	})
	if err != nil {
		return pinagent.ScheduleRun{}, err
	}
	return pinagent.ScheduleRun(updated), nil
}

func (r *PinAgentStore) ListScheduleRuns(ctx context.Context, ownerID, scheduleID string, limit int) ([]pinagent.ScheduleRun, error) {
	query := r.read.WithContext(ctx).Where("owner_id = ? AND schedule_id = ?", ownerID, scheduleID).
		Order("created_at DESC, id DESC")
	if limit > 0 {
		query = query.Limit(limit)
	}
	var records []scheduleRunRow
	if err := query.Find(&records).Error; err != nil {
		return nil, err
	}
	runs := make([]pinagent.ScheduleRun, len(records))
	for i, record := range records {
		runs[i] = pinagent.ScheduleRun(record)
	}
	return runs, nil
}

// Network databases store timestamps at microsecond precision, including values compared by the claim.
func (r *PinAgentStore) automationTime(value time.Time) time.Time {
	value = value.UTC()
	if engineOf(r.db) != engineSQLite {
		return value.Truncate(time.Microsecond)
	}
	return value
}

func (r *PinAgentStore) automationTimePtr(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	return new(r.automationTime(*value))
}

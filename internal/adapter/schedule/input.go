package schedule

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OXeu/shinona/internal/pinagent"
)

type CreateInput struct {
	Name           string
	Prompt         string
	Kind           string
	CronExpr       string
	Timezone       string
	RunAt          *time.Time
	DelaySeconds   *int64
	SessionMode    string
	OverlapPolicy  string
	Enabled        *bool
	TimeoutSeconds *int64
	ExpiresAt      *time.Time
	MaxRuns        *int64
	NotifyMode     string
	NotifyChannels []string
}

type UpdateInput struct {
	Name           *string    `json:"name"`
	Prompt         *string    `json:"prompt"`
	Kind           *string    `json:"kind"`
	CronExpr       *string    `json:"cron"`
	Timezone       *string    `json:"timezone"`
	RunAt          *time.Time `json:"run_at"`
	DelaySeconds   *int64     `json:"delay_seconds"`
	SessionMode    *string    `json:"session_mode"`
	OverlapPolicy  *string    `json:"overlap_policy"`
	Enabled        *bool      `json:"enabled"`
	TimeoutSeconds *int64     `json:"timeout_seconds"`
	ExpiresAt      *time.Time `json:"expires_at"`
	MaxRuns        *int64     `json:"max_runs"`
	NotifyMode     *string    `json:"notify_mode"`
	NotifyChannels *[]string  `json:"notify_channels"`
}

func (input CreateInput) updateInput() UpdateInput {
	patch := UpdateInput{
		Name: &input.Name, Prompt: &input.Prompt, Kind: &input.Kind,
		RunAt: input.RunAt, DelaySeconds: input.DelaySeconds, Enabled: input.Enabled,
		TimeoutSeconds: input.TimeoutSeconds, ExpiresAt: input.ExpiresAt, MaxRuns: input.MaxRuns,
	}
	if input.CronExpr != "" {
		patch.CronExpr = &input.CronExpr
	}
	if input.Timezone != "" {
		patch.Timezone = &input.Timezone
	}
	if input.SessionMode != "" {
		patch.SessionMode = &input.SessionMode
	}
	if input.OverlapPolicy != "" {
		patch.OverlapPolicy = &input.OverlapPolicy
	}
	if input.NotifyMode != "" {
		patch.NotifyMode = &input.NotifyMode
	}
	if input.NotifyChannels != nil {
		patch.NotifyChannels = &input.NotifyChannels
	}
	return patch
}

func configure(item *pinagent.Schedule, input UpdateInput, now time.Time) error {
	previous := *item
	if err := applyDetails(item, input); err != nil {
		return err
	}
	if err := applyLimits(item, input, now); err != nil {
		return err
	}
	if err := applyTiming(item, input, now); err != nil {
		return err
	}
	switch {
	case timingChanged(previous, *item) || previous.ExpiresAt != item.ExpiresAt || previous.MaxRuns != item.MaxRuns:
		return refreshNext(item, now)
	case input.Enabled != nil && item.Enabled:
		if recurrenceEnded(*item, now) {
			return invalid("schedule has ended; update its timing or limits before resuming")
		}
		return refreshNext(item, now)
	case !item.Enabled:
		item.NextRunAt = nil
	}
	return nil
}

func applyDetails(item *pinagent.Schedule, input UpdateInput) error {
	for _, field := range []struct {
		dest, value *string
		name        string
		limit       int
	}{
		{&item.Name, input.Name, "name", 80},
		{&item.Prompt, input.Prompt, "prompt", 4000},
	} {
		if field.value != nil {
			*field.dest = strings.TrimSpace(*field.value)
		}
		if *field.dest == "" || !utf8.ValidString(*field.dest) || utf8.RuneCountInString(*field.dest) > field.limit {
			return invalid(fmt.Sprintf("%s must have 1 to %d characters", field.name, field.limit))
		}
	}
	for _, field := range []struct {
		dest, value *string
		name        string
		allowed     []string
	}{
		{&item.SessionMode, input.SessionMode, "session_mode", []string{"main", "isolated"}},
		{&item.OverlapPolicy, input.OverlapPolicy, "overlap_policy", []string{"skip", "queue"}},
		{&item.NotifyMode, input.NotifyMode, "notify_mode", []string{"agent", "silent", "always", "on_error"}},
	} {
		if field.value != nil {
			*field.dest = *field.value
		}
		if !slices.Contains(field.allowed, *field.dest) {
			return invalid(field.name + " must be one of " + strings.Join(field.allowed, ", "))
		}
	}
	if input.NotifyChannels != nil {
		item.NotifyChannels = slices.Clone(*input.NotifyChannels)
	}
	if input.Enabled != nil {
		item.Enabled = *input.Enabled
	}
	return nil
}

func applyLimits(item *pinagent.Schedule, input UpdateInput, now time.Time) error {
	if input.MaxRuns != nil {
		if *input.MaxRuns < 0 {
			return invalid("max_runs must be nonnegative")
		}
		item.MaxRuns = *input.MaxRuns
	}
	switch {
	case input.TimeoutSeconds != nil && input.ExpiresAt != nil:
		return invalid("choose either timeout_seconds or expires_at")
	case input.TimeoutSeconds != nil:
		item.TimeoutSeconds, item.ExpiresAt = *input.TimeoutSeconds, nil
		if item.TimeoutSeconds != 0 {
			expires, err := futureTime(now, item.TimeoutSeconds, "timeout_seconds")
			if err != nil {
				return err
			}
			item.ExpiresAt = &expires
		}
	case input.ExpiresAt != nil:
		if !input.ExpiresAt.After(now) || input.ExpiresAt.UTC().Year() > 9999 {
			return invalid("expires_at must be a future timestamp")
		}
		item.TimeoutSeconds, item.ExpiresAt = 0, new(input.ExpiresAt.UTC())
	}
	return nil
}

func applyTiming(item *pinagent.Schedule, input UpdateInput, now time.Time) error {
	if input.Kind != nil {
		item.Kind = *input.Kind
	}
	if input.Timezone != nil {
		item.Timezone = cmp.Or(strings.TrimSpace(*input.Timezone), "UTC")
	}
	if input.CronExpr != nil {
		item.CronExpr = strings.TrimSpace(*input.CronExpr)
	}
	switch item.Kind {
	case "cron":
		if input.RunAt != nil || input.DelaySeconds != nil {
			return invalid("run_at and delay_seconds require kind once")
		}
		item.RunAt = nil
	case "once":
		if input.CronExpr != nil && item.CronExpr != "" {
			return invalid("cron requires kind cron")
		}
		item.CronExpr = ""
		return applyRunAt(item, input, now)
	default:
		return invalid("kind must be cron or once")
	}
	return nil
}

func applyRunAt(item *pinagent.Schedule, input UpdateInput, now time.Time) error {
	switch {
	case input.RunAt != nil && input.DelaySeconds != nil:
		return invalid("choose either run_at or delay_seconds")
	case input.RunAt != nil:
		if !input.RunAt.After(now) || input.RunAt.UTC().Year() > 9999 {
			return invalid("run_at must be a future timestamp")
		}
		item.RunAt = new(input.RunAt.UTC())
	case input.DelaySeconds != nil:
		at, err := futureTime(now, *input.DelaySeconds, "delay_seconds")
		if err != nil {
			return err
		}
		item.RunAt = &at
	case item.RunAt == nil:
		return invalid("run_at or delay_seconds is required for kind once")
	}
	return nil
}

func futureTime(now time.Time, seconds int64, field string) (time.Time, error) {
	if seconds <= 0 || now.Unix() > math.MaxInt64-seconds {
		return time.Time{}, invalid(field + " is out of range")
	}
	at := time.Unix(now.Unix()+seconds, int64(now.Nanosecond())).UTC()
	if !at.After(now) || at.Year() > 9999 {
		return time.Time{}, invalid(field + " is out of range")
	}
	return at, nil
}

func timingChanged(before, after pinagent.Schedule) bool {
	return before.Kind != after.Kind || before.CronExpr != after.CronExpr ||
		before.Timezone != after.Timezone || before.RunAt != after.RunAt
}

func recurrenceEnded(item pinagent.Schedule, now time.Time) bool {
	return item.MaxRuns > 0 && item.RunCount >= item.MaxRuns ||
		item.ExpiresAt != nil && !now.Before(*item.ExpiresAt) ||
		item.Kind == "once" && item.LastRunAt != nil && item.RunAt != nil && !item.RunAt.After(*item.LastRunAt)
}

func refreshNext(item *pinagent.Schedule, now time.Time) error {
	loc, err := loadTimezone(item.Timezone)
	if err != nil {
		return err
	}
	next, err := configuredOccurrence(*item, now, loc)
	if err != nil {
		return err
	}
	item.NextRunAt = nil
	if item.Enabled && !recurrenceEnded(*item, now) && beforeExpiry(*item, *next) {
		item.NextRunAt = next
	}
	return nil
}

func configuredOccurrence(item pinagent.Schedule, now time.Time, loc *time.Location) (*time.Time, error) {
	if item.Kind == "cron" {
		next, err := cronOccurrence(item.CronExpr, now, loc)
		if err != nil {
			return nil, err
		}
		if next == nil {
			return nil, invalid("cron has no occurrence in the next five years")
		}
		return next, nil
	}
	if item.RunAt == nil {
		return nil, invalid("run_at or delay_seconds is required for kind once")
	}
	if item.RunAt.After(now) {
		return item.RunAt, nil
	}
	return &now, nil
}

func loadTimezone(name string) (*time.Location, error) {
	if name == "Local" {
		return nil, invalid("timezone must be an IANA timezone")
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid timezone %q: %w", pinagent.ErrInvalid, name, err)
	}
	return loc, nil
}

func cronOccurrence(expr string, now time.Time, loc *time.Location) (*time.Time, error) {
	spec, err := ParseCron(expr)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", pinagent.ErrInvalid, err)
	}
	next, ok := spec.Next(now, loc)
	if !ok || next.UTC().Year() > 9999 {
		return nil, nil
	}
	return new(next.UTC()), nil
}

func beforeExpiry(item pinagent.Schedule, next time.Time) bool {
	return item.ExpiresAt == nil || next.Before(*item.ExpiresAt)
}

package notify

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/OXeu/shinona/internal/pinagent"
)

const (
	severityInfo   = "info"
	severityWarn   = "warn"
	severityUrgent = "urgent"
	clockLayout    = "15:04"
)

func (s *Service) GetPreferences(ctx context.Context, owner string) (pinagent.NotificationPreferences, error) {
	prefs, err := s.Notifications.GetNotificationPreferences(ctx, owner)
	if errors.Is(err, pinagent.ErrNotFound) {
		return pinagent.NotificationPreferences{
			OwnerID: owner, QuietStart: "22:00", QuietEnd: "08:00", Timezone: "UTC", MinExternalSeverity: severityInfo,
		}, nil
	}
	return prefs, err
}

func (s *Service) SavePreferences(
	ctx context.Context, owner string, input pinagent.NotificationPreferences,
) (pinagent.NotificationPreferences, error) {
	if _, err := quietMinutes(input.QuietStart); err != nil {
		return pinagent.NotificationPreferences{}, fmt.Errorf("%w: quiet start must use HH:MM", pinagent.ErrInvalid)
	}
	if _, err := quietMinutes(input.QuietEnd); err != nil {
		return pinagent.NotificationPreferences{}, fmt.Errorf("%w: quiet end must use HH:MM", pinagent.ErrInvalid)
	}
	if _, err := quietLocation(input.Timezone); err != nil {
		return pinagent.NotificationPreferences{}, err
	}
	if severityRank(input.MinExternalSeverity) < 0 {
		return pinagent.NotificationPreferences{}, fmt.Errorf("%w: invalid minimum external severity", pinagent.ErrInvalid)
	}
	input.OwnerID = owner
	return s.Notifications.SaveNotificationPreferences(ctx, input)
}

// IsQuiet reports whether now falls in the configured local interval [start, end).
// Equal start and end times define an empty interval.
func IsQuiet(prefs pinagent.NotificationPreferences, now time.Time) bool {
	if !prefs.QuietHoursEnabled {
		return false
	}
	start, startErr := quietMinutes(prefs.QuietStart)
	end, endErr := quietMinutes(prefs.QuietEnd)
	location, locationErr := quietLocation(prefs.Timezone)
	if startErr != nil || endErr != nil || locationErr != nil {
		return false
	}
	local := now.In(location)
	minute := local.Hour()*60 + local.Minute()
	if start > end {
		return minute >= start || minute < end
	}
	return minute >= start && minute < end
}

func quietMinutes(value string) (int, error) {
	parsed, err := time.Parse(clockLayout, value)
	if err != nil || len(value) != len(clockLayout) {
		return 0, pinagent.ErrInvalid
	}
	return parsed.Hour()*60 + parsed.Minute(), nil
}

func quietLocation(name string) (*time.Location, error) {
	location, err := time.LoadLocation(name)
	if name == "" || name == "Local" || err != nil {
		return nil, fmt.Errorf("%w: quiet hours timezone must be an IANA timezone", pinagent.ErrInvalid)
	}
	return location, nil
}

func severityRank(severity string) int {
	switch severity {
	case severityInfo:
		return 0
	case severityWarn:
		return 1
	case severityUrgent:
		return 2
	default:
		return -1
	}
}

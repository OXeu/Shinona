package schedule

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

type cronField struct {
	values   uint64
	wildcard bool
}

func (f cronField) matches(value int) bool {
	return f.values&(1<<value) != 0
}

// CronSpec represents a five-field cron expression.
type CronSpec struct {
	minute, hour, day, month, weekday cronField
}

// ParseCron parses numeric cron fields and the standard supported macros.
func ParseCron(expr string) (CronSpec, error) {
	switch strings.TrimSpace(expr) {
	case "@hourly":
		expr = "0 * * * *"
	case "@daily", "@midnight":
		expr = "0 0 * * *"
	case "@weekly":
		expr = "0 0 * * 0"
	case "@monthly":
		expr = "0 0 1 * *"
	}
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return CronSpec{}, fmt.Errorf("cron must have five fields")
	}

	var spec CronSpec
	for i, field := range []struct {
		name      string
		low, high int
		dest      *cronField
	}{
		{"minute", 0, 59, &spec.minute},
		{"hour", 0, 23, &spec.hour},
		{"day of month", 1, 31, &spec.day},
		{"month", 1, 12, &spec.month},
		{"day of week", 0, 7, &spec.weekday},
	} {
		value, err := parseCronField(fields[i], field.low, field.high)
		if err != nil {
			return CronSpec{}, fmt.Errorf("cron %s: %w", field.name, err)
		}
		*field.dest = value
	}
	if spec.weekday.matches(7) {
		spec.weekday.values |= 1
	}
	return spec, nil
}

func parseCronField(expr string, low, high int) (cronField, error) {
	var field cronField
	for part := range strings.SplitSeq(expr, ",") {
		base, stepText, stepped := strings.Cut(part, "/")
		step := 1
		if stepped {
			var ok bool
			step, ok = cronNumber(stepText)
			if !ok || step == 0 {
				return cronField{}, fmt.Errorf("invalid step in %q", part)
			}
		}
		start, end, err := cronRange(base, low, high, stepped)
		if err != nil {
			return cronField{}, err
		}
		field.wildcard = field.wildcard || base == "*"
		// Cap the increment at one more than the range to avoid integer overflow.
		for value := start; value <= end; value += min(step, end-start+1) {
			field.values |= 1 << value
		}
	}
	return field, nil
}

func cronRange(base string, low, high int, stepped bool) (int, int, error) {
	if base == "*" {
		return low, high, nil
	}
	first, last, ranged := strings.Cut(base, "-")
	start, ok := cronNumber(first)
	if !ok || start < low || start > high {
		return 0, 0, fmt.Errorf("invalid value %q", base)
	}
	if !ranged && !stepped {
		return start, start, nil
	}
	end, ok := cronNumber(last)
	if !ranged || !ok || end < start || end > high {
		return 0, 0, fmt.Errorf("invalid range %q", base)
	}
	return start, end, nil
}

func cronNumber(text string) (int, bool) {
	for _, digit := range text {
		if digit < '0' || digit > '9' {
			return 0, false
		}
	}
	value, err := strconv.Atoi(text)
	return value, err == nil
}

// Next returns the first matching instant strictly after after, searching up to five years.
// Iterating over instants skips nonexistent local minutes and visits both copies of repeated minutes.
func (s CronSpec) Next(after time.Time, loc *time.Location) (time.Time, bool) {
	if loc == nil {
		loc = time.UTC
	}
	limit := after.UTC().AddDate(5, 0, 0)
	local := after.In(loc)
	next := advanceCron(local, untilNextMinute(local))
	for !next.After(limit) {
		if next.Second() != 0 || next.Nanosecond() != 0 {
			next = advanceCron(next, untilNextMinute(next))
			continue
		}
		delay := time.Minute
		switch {
		case !s.matchesDate(next):
			delay *= time.Duration((24-next.Hour())*60 - next.Minute())
		case !s.hour.matches(next.Hour()):
			delay *= time.Duration(60 - next.Minute())
		case s.minute.matches(next.Minute()):
			return next, true
		}
		next = advanceCron(next, delay)
	}
	return time.Time{}, false
}

func untilNextMinute(t time.Time) time.Duration {
	return time.Minute - time.Duration(t.Second())*time.Second - time.Duration(t.Nanosecond())
}

// Jump over unmatched local time, stopping at offset changes so no matching wall time is skipped.
func advanceCron(t time.Time, delay time.Duration) time.Time {
	next := t.Add(delay)
	_, zoneEnd := t.ZoneBounds()
	if zoneEnd.After(t) && zoneEnd.Before(next) {
		return zoneEnd
	}
	return next
}

func (s CronSpec) matchesDate(t time.Time) bool {
	if !s.month.matches(int(t.Month())) {
		return false
	}
	day, weekday := s.day.matches(t.Day()), s.weekday.matches(int(t.Weekday()))
	if s.day.wildcard || s.weekday.wildcard {
		return day && weekday
	}
	return day || weekday
}

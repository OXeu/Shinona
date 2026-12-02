package schedule

import (
	"testing"
	"time"
)

func TestCronNext(t *testing.T) {
	for _, test := range []struct {
		name, expression, zone string
		after, want            string
	}{
		{"wildcards", "* * * * *", "UTC", "2026-03-03T11:07:22.5Z", "2026-03-03T11:08:00Z"},
		{"steps and lists", "*/15,7 8-12/2 * 1,3 2-4", "UTC", "2026-03-03T08:00:00Z", "2026-03-03T08:07:00Z"},
		{"stepped hour", "0 8-12/2 * * *", "UTC", "2026-03-03T08:00:00Z", "2026-03-03T10:00:00Z"},
		{"hourly", "@hourly", "UTC", "2026-03-03T23:00:00Z", "2026-03-04T00:00:00Z"},
		{"daily", " @daily ", "UTC", "2026-03-03T11:07:00Z", "2026-03-04T00:00:00Z"},
		{"midnight", "@midnight", "Asia/Kathmandu", "2026-03-03T11:07:00Z", "2026-03-04T00:00:00+05:45"},
		{"weekly", "@weekly", "UTC", "2026-03-03T11:07:00Z", "2026-03-08T00:00:00Z"},
		{"monthly", "@monthly", "UTC", "2026-12-03T11:07:00Z", "2027-01-01T00:00:00Z"},
		{"Sunday alias", "0 0 * * 7", "UTC", "2026-03-03T11:07:00Z", "2026-03-08T00:00:00Z"},
		{"Sunday range", "0 0 * * 5-7/2", "UTC", "2026-03-06T00:00:00Z", "2026-03-08T00:00:00Z"},
		{"restricted day fields", "0 0 15 * 1", "UTC", "2026-06-08T00:00:00Z", "2026-06-15T00:00:00Z"},
		{"restricted weekday matches first", "0 0 25 * 1", "UTC", "2026-06-08T00:00:00Z", "2026-06-15T00:00:00Z"},
		{"restricted day matches first", "0 0 12 * 1", "UTC", "2026-06-08T00:00:00Z", "2026-06-12T00:00:00Z"},
		{"leap day", "0 0 29 2 *", "UTC", "2024-02-29T00:00:00Z", "2028-02-29T00:00:00Z"},
		{"DST gap", "30 2 * * *", "America/New_York", "2026-03-07T08:00:00Z", "2026-03-09T02:30:00-04:00"},
		{"DST repeat first", "30 1 * * *", "America/New_York", "2026-11-01T04:00:00Z", "2026-11-01T01:30:00-04:00"},
		{"DST repeat second", "30 1 * * *", "America/New_York", "2026-11-01T05:30:00Z", "2026-11-01T01:30:00-05:00"},
		{"DST repeat after later wall time", "30 1 * * *", "America/New_York",
			"2026-11-01T05:50:00Z", "2026-11-01T01:30:00-05:00"},
	} {
		t.Run(test.name, func(t *testing.T) {
			spec, err := ParseCron(test.expression)
			if err != nil {
				t.Fatal(err)
			}
			loc, err := time.LoadLocation(test.zone)
			if err != nil {
				t.Fatal(err)
			}
			next, ok := spec.Next(parseTime(t, test.after), loc)
			if !ok || !next.Equal(parseTime(t, test.want)) || next.Location() != loc {
				t.Fatalf("next = %v, %t, want %s in %s", next, ok, test.want, loc)
			}
		})
	}
}

func TestCronInvalidExpressions(t *testing.T) {
	for _, expr := range []string{
		"", "* * * *", "* * * * * *", "@yearly", "60 * * * *", "* 24 * * *", "* * 0 * *",
		"* * 32 * *", "* * * 13 *", "* * * * 8", "*/0 * * * *", "*/-2 * * * *",
		"*/ * * * *", "5/2 * * * *", "8-3 * * * *", "*/2/3 * * * *", "1, * * * *",
		"+1 * * * *", "1,-1 * * * *", "1--2 * * * *", "* * * JAN *",
	} {
		if _, err := ParseCron(expr); err == nil {
			t.Errorf("ParseCron(%q) accepted invalid syntax", expr)
		}
	}
}

func TestCronFiveYearBound(t *testing.T) {
	for _, expr := range []string{"0 0 31 2 *", "0 0 29 2 *"} {
		spec, err := ParseCron(expr)
		if err != nil {
			t.Fatal(err)
		}
		after := parseTime(t, "2096-03-01T00:00:00Z")
		if next, ok := spec.Next(after, nil); ok || !next.IsZero() {
			t.Errorf("Next(%q) = %v, %t", expr, next, ok)
		}
	}
}

func parseTime(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func TestCronMinuteBoundaryWithOffsetSeconds(t *testing.T) {
	spec, err := ParseCron("* * * * *")
	if err != nil {
		t.Fatal(err)
	}
	loc := time.FixedZone("Offset with seconds", 34)
	next, ok := spec.Next(parseTime(t, "2026-03-03T11:07:22.5Z"), loc)
	if !ok || !next.Equal(parseTime(t, "2026-03-03T11:07:26Z")) || next.Second() != 0 {
		t.Fatalf("next local minute = %v, %t", next, ok)
	}
}

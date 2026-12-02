package notify

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/pinagent"
)

func TestPreferencesDefaultsAndValidation(t *testing.T) {
	s, _ := testService(t)
	ctx := t.Context()
	defaults, err := s.GetPreferences(ctx, testOwner)
	if err != nil || defaults.OwnerID != testOwner || defaults.QuietHoursEnabled || defaults.QuietStart != "22:00" ||
		defaults.QuietEnd != "08:00" || defaults.Timezone != "UTC" || defaults.MinExternalSeverity != severityInfo {
		t.Fatalf("default preferences = %+v, %v", defaults, err)
	}
	for _, change := range []func(*pinagent.NotificationPreferences){
		func(p *pinagent.NotificationPreferences) { p.QuietStart = "7:00" },
		func(p *pinagent.NotificationPreferences) { p.QuietEnd = "24:00" },
		func(p *pinagent.NotificationPreferences) { p.QuietEnd = "10:60" },
		func(p *pinagent.NotificationPreferences) { p.Timezone = "Bad/Location" },
		func(p *pinagent.NotificationPreferences) { p.Timezone = "Local" },
		func(p *pinagent.NotificationPreferences) { p.MinExternalSeverity = "error" },
	} {
		invalid := defaults
		change(&invalid)
		if _, err := s.SavePreferences(ctx, testOwner, invalid); !errors.Is(err, pinagent.ErrInvalid) {
			t.Errorf("invalid preferences %+v returned %v", invalid, err)
		}
	}
	input := defaults
	input.OwnerID, input.QuietHoursEnabled = otherOwner, true
	input.Timezone, input.MinExternalSeverity = "America/New_York", severityWarn
	saved, err := s.SavePreferences(ctx, testOwner, input)
	if err != nil || saved.OwnerID != testOwner || saved.Timezone != input.Timezone || !saved.QuietHoursEnabled ||
		saved.MinExternalSeverity != severityWarn {
		t.Fatalf("saved preferences = %+v, %v", saved, err)
	}
	other, err := s.GetPreferences(ctx, otherOwner)
	if err != nil || other.QuietHoursEnabled || other.Timezone != "UTC" {
		t.Fatalf("other account preferences = %+v, %v", other, err)
	}
}

func TestIsQuiet(t *testing.T) {
	for _, tc := range []struct {
		name, start, end string
		enabled          bool
		utcHour, utcMin  int
		want             bool
	}{
		{"same-day before start", "13:00", "15:00", true, 16, 59, false},
		{"same-day start", "13:00", "15:00", true, 17, 0, true},
		{"same-day end", "13:00", "15:00", true, 19, 0, false},
		{"overnight evening", "22:00", "08:00", true, 2, 0, true},
		{"overnight morning", "22:00", "08:00", true, 11, 59, true},
		{"overnight end", "22:00", "08:00", true, 12, 0, false},
		{"empty window", "13:00", "13:00", true, 17, 0, false},
		{"disabled", "13:00", "15:00", false, 17, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prefs := pinagent.NotificationPreferences{
				QuietHoursEnabled: tc.enabled, QuietStart: tc.start, QuietEnd: tc.end, Timezone: "America/New_York",
			}
			now := time.Date(2026, 7, 15, tc.utcHour, tc.utcMin, 0, 0, time.UTC)
			if got := IsQuiet(prefs, now); got != tc.want {
				t.Errorf("IsQuiet at %s = %t, want %t", now, got, tc.want)
			}
		})
	}
}

func TestDispatchPreferenceGating(t *testing.T) {
	s, _ := testService(t)
	s.AllowPrivateEndpoints = true
	var received atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { received.Add(1) }))
	defer server.Close()
	createTestChannel(t, s, "webhook", server.URL, true)

	ctx := t.Context()
	prefs, err := s.GetPreferences(ctx, testOwner)
	if err != nil {
		t.Fatal(err)
	}
	prefs.QuietHoursEnabled, prefs.MinExternalSeverity = true, severityWarn
	if _, err := s.SavePreferences(ctx, testOwner, prefs); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		hour     int
		severity string
		status   string
		pushed   int32
	}{
		{23, severityInfo, statusQuietHours, 0},
		{2, severityWarn, statusQuietHours, 0},
		{2, severityUrgent, statusSent, 1},
		{8, severityInfo, statusInAppOnly, 1},
		{8, severityWarn, statusSent, 2},
	} {
		s.Now = func() time.Time { return time.Date(2026, 6, 1, tc.hour, 0, 0, 0, time.UTC) }
		n, err := s.Dispatch(ctx, testOwner, DispatchInput{Title: "Status report", Severity: tc.severity, External: true})
		if err != nil || n.DeliveryStatus != tc.status || n.Silenced || received.Load() != tc.pushed {
			t.Errorf("%d:00/%s dispatch = %+v, requests = %d, error = %v", tc.hour, tc.severity, n, received.Load(), err)
		}
	}
	if unread, err := s.CountUnread(ctx, testOwner); err != nil || unread != 5 {
		t.Fatalf("unread entries = %d, %v", unread, err)
	}
}

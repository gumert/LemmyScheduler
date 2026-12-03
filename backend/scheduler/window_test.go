package scheduler

import (
	"testing"
	"time"
)

func TestNewWindowValidation(t *testing.T) {
	valid := [][3]string{{"00:00", "24:00", "UTC"}, {"09:00", "22:30", "Europe/Paris"}, {"22:00", "06:00", "America/New_York"}}
	for _, v := range valid {
		if _, err := NewWindow(v[0], v[1], v[2]); err != nil {
			t.Errorf("%v: %v", v, err)
		}
	}
	invalid := [][3]string{
		{"9:00", "22:00", "UTC"}, {"09:00", "22:60", "UTC"}, {"24:00", "22:00", "UTC"}, {"09:00", "25:00", "UTC"},
		{"09:00", "09:00", "UTC"}, {"09:00", "00:00", "UTC"}, {"09:00", "22:00", "Nowhere/Land"}, {"09:00", "22:00", ""},
		{"09:00", "22:00", "Local"}, {"", "22:00", "UTC"},
	}
	for _, v := range invalid {
		if _, err := NewWindow(v[0], v[1], v[2]); err == nil {
			t.Errorf("%v: expected an error", v)
		}
	}
}

func TestConfigFromEnv(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	c, err := ConfigFromEnv(env(nil))
	if err != nil || c.DryRun || !c.Window.unrestricted() || c.Window.Zone() != "UTC" {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	c, err = ConfigFromEnv(env(map[string]string{"POSTING_WINDOW_START": "08:00", "POSTING_WINDOW_END": "20:00", "POSTING_WINDOW_TZ": "Europe/Paris", "SCHEDULER_DRY_RUN": "true"}))
	if err != nil || !c.DryRun || c.Window.Zone() != "Europe/Paris" || c.Window.unrestricted() {
		t.Fatalf("configured: %+v %v", c, err)
	}
	for _, bad := range []map[string]string{{"SCHEDULER_DRY_RUN": "maybe"}, {"POSTING_WINDOW_TZ": "bogus"}, {"POSTING_WINDOW_START": "8am"}} {
		if _, err := ConfigFromEnv(env(bad)); err == nil {
			t.Errorf("%v: expected an error", bad)
		}
	}
}

func TestWindowContains(t *testing.T) {
	day, _ := NewWindow("09:00", "17:00", "America/New_York")
	night, _ := NewWindow("22:00", "06:00", "UTC")
	at := func(h, m int) time.Time { return time.Date(2026, 1, 15, h, m, 0, 0, time.UTC) }
	cases := []struct {
		name string
		w    Window
		t    time.Time
		want bool
	}{
		{"day open (14:00Z is 09:00 EST)", day, at(14, 0), true},
		{"day before open", day, at(13, 59), false},
		{"day end is exclusive (22:00Z is 17:00 EST)", day, at(22, 0), false},
		{"night late", night, at(23, 0), true},
		{"night early", night, at(5, 59), true},
		{"night closed", night, at(6, 0), false},
	}
	for _, c := range cases {
		if got := c.w.Contains(c.t); got != c.want {
			t.Errorf("%s: got %t", c.name, got)
		}
	}
}

func TestClosedSince(t *testing.T) {
	w, _ := NewWindow("09:00", "17:00", "UTC")
	night, _ := NewWindow("22:00", "06:00", "UTC")
	at := func(d, h, m int) time.Time { return time.Date(2026, 1, d, h, m, 0, 0, time.UTC) }
	cases := []struct {
		name       string
		w          Window
		since, now time.Time
		want       bool
	}{
		{"still open the same day", w, at(10, 10, 0), at(10, 16, 59), false},
		{"closed the same day", w, at(10, 10, 0), at(10, 17, 0), true},
		{"due after hours, window not yet reopened and closed", w, at(10, 18, 0), at(11, 16, 0), false},
		{"due after hours, reopened and closed", w, at(10, 18, 0), at(11, 17, 0), true},
		{"overnight window closes next morning", night, at(10, 23, 0), at(11, 6, 0), true},
		{"overnight window still open", night, at(10, 23, 0), at(11, 5, 59), false},
	}
	for _, c := range cases {
		if got := c.w.ClosedSince(c.since, c.now); got != c.want {
			t.Errorf("%s: got %t", c.name, got)
		}
	}
	always, _ := NewWindow("00:00", "24:00", "UTC")
	if always.ClosedSince(at(1, 0, 0), at(30, 0, 0)) {
		t.Error("an unrestricted window never closes")
	}
}

func TestShiftDaysAcrossDST(t *testing.T) {
	w, _ := NewWindow("09:00", "17:00", "America/New_York")
	loc := w.loc
	// US daylight saving time began 2026-03-08. The post was due at 10:00 local.
	due := time.Date(2026, 3, 7, 10, 0, 0, 0, loc)
	now := time.Date(2026, 3, 9, 12, 0, 0, 0, loc)
	days := w.ShiftDays(due, now)
	if days != 3 {
		t.Fatalf("days = %d, want 3", days)
	}
	if shifted := due.AddDate(0, 0, days); shifted.Hour() != 10 || !shifted.After(now) {
		t.Fatalf("shifted = %v", shifted)
	}
	// One minute before the shifted time stays in the same day count.
	if got := w.ShiftDays(due, time.Date(2026, 3, 9, 9, 59, 0, 0, loc)); got != 2 {
		t.Fatalf("days = %d, want 2", got)
	}
}

package scheduler

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const minutesPerDay = 24 * 60

// Window is the daily span of hours in which posts may be published, expressed
// in an explicit zone rather than the server's local zone. It may wrap past
// midnight (for example 22:00 to 06:00).
type Window struct {
	start, end int // minutes after local midnight; end is in (0, 1440]
	loc        *time.Location
}

// NewWindow parses HH:MM wall-clock times in the IANA zone. The end may be
// "24:00", so 00:00-24:00 means unrestricted. A window whose start equals its
// end is rejected as ambiguous.
func NewWindow(start, end, zone string) (Window, error) {
	loc, err := time.LoadLocation(zone)
	if zone == "" || zone == "Local" || err != nil {
		return Window{}, fmt.Errorf("POSTING_WINDOW_TZ %q is not an IANA time zone name such as Europe/Paris", zone)
	}
	s, err := parseClock(start, minutesPerDay-1)
	if err != nil {
		return Window{}, fmt.Errorf("POSTING_WINDOW_START %q: %w", start, err)
	}
	e, err := parseClock(end, minutesPerDay)
	if err != nil {
		return Window{}, fmt.Errorf("POSTING_WINDOW_END %q: %w", end, err)
	}
	if s == e || e == 0 {
		return Window{}, errors.New("POSTING_WINDOW_START and POSTING_WINDOW_END must differ, and the end may not be 00:00 (use 24:00)")
	}
	return Window{start: s, end: e, loc: loc}, nil
}

func parseClock(value string, max int) (int, error) {
	hours, minutes, ok := strings.Cut(value, ":")
	h, errH := strconv.Atoi(hours)
	m, errM := strconv.Atoi(minutes)
	if !ok || len(hours) != 2 || len(minutes) != 2 || errH != nil || errM != nil || h < 0 || m < 0 || m > 59 {
		return 0, errors.New("must be HH:MM")
	}
	if total := h*60 + m; total <= max {
		return total, nil
	}
	return 0, errors.New("is out of range")
}

// Zone is the IANA name of the window's zone.
func (w Window) Zone() string { return w.loc.String() }

func (w Window) unrestricted() bool { return w.start == 0 && w.end == minutesPerDay }

// Contains reports whether t falls inside the window.
func (w Window) Contains(t time.Time) bool {
	if w.unrestricted() {
		return true
	}
	local := t.In(w.loc)
	minute := local.Hour()*60 + local.Minute()
	if w.start < w.end {
		return minute >= w.start && minute < w.end
	}
	return minute >= w.start || minute < w.end
}

// ClosedSince reports whether the window closed at least once in (since, now].
// An unrestricted window never closes.
func (w Window) ClosedSince(since, now time.Time) bool {
	if w.unrestricted() {
		return false
	}
	day := since.In(w.loc)
	for {
		closeAt := time.Date(day.Year(), day.Month(), day.Day(), 0, w.end, 0, 0, w.loc)
		if closeAt.After(since) {
			return !closeAt.After(now)
		}
		day = day.AddDate(0, 0, 1)
	}
}

// ShiftDays returns the smallest whole number of calendar days, counted in the
// window's zone, that moves t into the future relative to now.
func (w Window) ShiftDays(t, now time.Time) int {
	local := t.In(w.loc)
	days := 1
	for !local.AddDate(0, 0, days).After(now) {
		days++
	}
	return days
}

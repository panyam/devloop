package dagbump

import (
	"fmt"
	"strings"
	"time"
)

// ReleaseWindow is a span of the week when apply may release. Days are
// mon..sun; Hours is "HH:MM-HH:MM" in TZ (default: the local zone), end
// exclusive. An end at or before the start runs past midnight.
type ReleaseWindow struct {
	Days  []string `yaml:"days,omitempty"`
	Hours string   `yaml:"hours,omitempty"`
	TZ    string   `yaml:"tz,omitempty"`
}

// Freeze stops apply from running the named units (unit or project names;
// none means every unit) from From through Until, both dates inclusive.
type Freeze struct {
	Units  []string `yaml:"units,omitempty"`
	From   string   `yaml:"from,omitempty"`
	Until  string   `yaml:"until"`
	Reason string   `yaml:"reason,omitempty"`
}

var weekdays = map[string]time.Weekday{"sun": time.Sunday, "mon": time.Monday, "tue": time.Tuesday,
	"wed": time.Wednesday, "thu": time.Thursday, "fri": time.Friday, "sat": time.Saturday}

const freezeDate = "2006-01-02"

func (w ReleaseWindow) validate() error {
	for _, d := range w.Days {
		if _, ok := weekdays[strings.ToLower(d)]; !ok {
			return fmt.Errorf("release_windows: day %q is not one of mon tue wed thu fri sat sun", d)
		}
	}
	if w.Hours != "" {
		if _, _, err := parseHours(w.Hours); err != nil {
			return err
		}
	}
	if w.TZ != "" {
		if _, err := time.LoadLocation(w.TZ); err != nil {
			return fmt.Errorf("release_windows: tz %q: %w", w.TZ, err)
		}
	}
	return nil
}

func parseHours(s string) (start, end int, err error) {
	a, b, ok := strings.Cut(s, "-")
	if !ok {
		return 0, 0, fmt.Errorf("release_windows: hours %q is not HH:MM-HH:MM", s)
	}
	minutes := func(x string) (int, error) {
		t, err := time.Parse("15:04", strings.TrimSpace(x))
		if err != nil {
			return 0, fmt.Errorf("release_windows: hours %q is not HH:MM-HH:MM", s)
		}
		return t.Hour()*60 + t.Minute(), nil
	}
	if start, err = minutes(a); err != nil {
		return
	}
	end, err = minutes(b)
	return
}

// contains reports whether now falls inside the window. A window past
// midnight belongs to the day it starts on.
func (w ReleaseWindow) contains(now time.Time) bool {
	if w.TZ != "" {
		loc, _ := time.LoadLocation(w.TZ)
		now = now.In(loc)
	}
	start, end := 0, 24*60
	if w.Hours != "" {
		start, end, _ = parseHours(w.Hours)
	}
	m := now.Hour()*60 + now.Minute()
	day := now.Weekday()
	if end <= start {
		if m >= end && m < start {
			return false
		}
		if m < end {
			day = (day + 6) % 7
		}
	} else if m < start || m >= end {
		return false
	}
	if len(w.Days) == 0 {
		return true
	}
	for _, d := range w.Days {
		if weekdays[strings.ToLower(d)] == day {
			return true
		}
	}
	return false
}

func (f Freeze) validate() error {
	if f.Until == "" {
		return fmt.Errorf("freeze: every entry needs until: YYYY-MM-DD")
	}
	for _, d := range []string{f.From, f.Until} {
		if d == "" {
			continue
		}
		if _, err := time.Parse(freezeDate, d); err != nil {
			return fmt.Errorf("freeze: %q is not a YYYY-MM-DD date", d)
		}
	}
	return nil
}

// covers reports whether the freeze holds unit (named unit, in project) on
// now's date in the local zone.
func (f Freeze) covers(unit, project string, now time.Time) bool {
	today := now.Format(freezeDate)
	if today > f.Until || (f.From != "" && today < f.From) {
		return false
	}
	if len(f.Units) == 0 {
		return true
	}
	for _, n := range f.Units {
		if n == unit || n == project {
			return true
		}
	}
	return false
}

// Frozen returns the freeze that holds the unit at now, or nil.
func (m *Manifest) Frozen(unit, project string, now time.Time) *Freeze {
	for i := range m.Freeze {
		if m.Freeze[i].covers(unit, project, now) {
			return &m.Freeze[i]
		}
	}
	return nil
}

// InWindow reports whether now falls in a release window. A manifest
// without windows is always open.
func (m *Manifest) InWindow(now time.Time) bool {
	if len(m.ReleaseWindows) == 0 {
		return true
	}
	for _, w := range m.ReleaseWindows {
		if w.contains(now) {
			return true
		}
	}
	return false
}

// Gate says why a unit may not run at now: a freeze that holds it, or, unless
// ignoreWindow, a time outside every release window. nil means go.
func (m *Manifest) Gate(unit, project string, now time.Time, ignoreWindow bool) error {
	if f := m.Frozen(unit, project, now); f != nil {
		msg := fmt.Sprintf("%s is frozen until %s", unit, f.Until)
		if f.Reason != "" {
			msg += " (" + f.Reason + ")"
		}
		return fmt.Errorf("%s; --ignore-window does not lift a freeze", msg)
	}
	if !ignoreWindow && !m.InWindow(now) {
		return fmt.Errorf("%s is outside every release window in %s; wait, or pass --ignore-window", now.Format("Mon 15:04 MST"), CompactPath(m.Path()))
	}
	return nil
}

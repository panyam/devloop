package dagbump

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func at(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse("Mon 2006-01-02 15:04 MST", s)
	must(t, err)
	return v
}

func TestReleaseWindowContains(t *testing.T) {
	office := ReleaseWindow{Days: []string{"mon", "tue", "wed", "thu", "fri"}, Hours: "09:00-17:00", TZ: "UTC"}
	night := ReleaseWindow{Days: []string{"fri"}, Hours: "22:00-02:00", TZ: "UTC"}
	ny := ReleaseWindow{Hours: "09:00-17:00", TZ: "America/New_York"}
	for _, tc := range []struct {
		w    ReleaseWindow
		now  string
		want bool
	}{
		{office, "Mon 2026-12-07 10:00 UTC", true},
		{office, "Mon 2026-12-07 08:59 UTC", false},
		{office, "Mon 2026-12-07 17:00 UTC", false},
		{office, "Sat 2026-12-12 10:00 UTC", false},
		{night, "Fri 2026-12-11 23:00 UTC", true},
		{night, "Sat 2026-12-12 01:30 UTC", true},
		{night, "Sat 2026-12-12 03:00 UTC", false},
		{night, "Thu 2026-12-10 23:00 UTC", false},
		{ny, "Mon 2026-12-07 14:00 UTC", true},
		{ny, "Mon 2026-12-07 13:00 UTC", false},
	} {
		if got := tc.w.contains(at(t, tc.now)); got != tc.want {
			t.Errorf("%+v at %s = %v, want %v", tc.w, tc.now, got, tc.want)
		}
	}
}

func TestManifestValidatesWindowsAndFreezes(t *testing.T) {
	for body, want := range map[string]string{
		"release_windows: [{days: [funday]}]\n":       "funday",
		"release_windows: [{hours: 9-5}]\n":           "HH:MM-HH:MM",
		"release_windows: [{tz: Mars/Olympus}]\n":     "Mars/Olympus",
		"freeze: [{units: [kit]}]\n":                  "until",
		"freeze: [{until: 2026-12-40}]\n":             "2026-12-40",
		"freeze: [{from: soon, until: 2026-12-20}]\n": "soon",
	} {
		path := filepath.Join(t.TempDir(), "m.yml")
		must(t, os.WriteFile(path, []byte(body+"projects: []\n"), 0o644))
		if _, err := LoadManifest(path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", strings.TrimSpace(body), err, want)
		}
	}
}

func filledPlan(t *testing.T, m *Manifest) (*PlanFile, string) {
	pf, path := writePlan(t, m, "base")
	for _, pu := range pf.Units {
		pu.Bump, pu.Notes = "patch", "notes\n"
	}
	must(t, pf.Save(path))
	return pf, path
}

func statuses(t *testing.T, path string) string {
	pf, err := LoadPlanFile(path)
	must(t, err)
	var out []string
	for _, pu := range pf.Units {
		out = append(out, pu.Unit+"="+pu.Status)
	}
	return strings.Join(out, " ")
}

func TestApplyRefusesOutsideWindow(t *testing.T) {
	m, _, base, _ := applyFixture(t)
	m.ReleaseWindows = []ReleaseWindow{{Days: []string{"sat"}}}
	monday := func() time.Time { return at(t, "Mon 2026-12-07 10:00 UTC") }
	pf, path := filledPlan(t, m)
	err := Apply(m, pf, ApplyOptions{Out: &strings.Builder{}, Now: monday})
	if err == nil || !strings.Contains(err.Error(), "outside every release window") {
		t.Fatalf("err = %v", err)
	}
	if got := statuses(t, path); got != "base=pending mid=pending" {
		t.Errorf("statuses = %s", got)
	}
	if tags := gitOut(t, base, "tag", "--list", "v0.1.1"); tags != "" {
		t.Errorf("base tagged %s outside the window", tags)
	}
	pf, _ = LoadPlanFile(path)
	must(t, Apply(m, pf, ApplyOptions{Out: &strings.Builder{}, Now: monday, IgnoreWindow: true}))
	if got := statuses(t, path); got != "base=done mid=done" {
		t.Errorf("with --ignore-window, statuses = %s", got)
	}
}

func TestApplyRefusesFrozenUnit(t *testing.T) {
	m, _, _, _ := applyFixture(t)
	m.Freeze = []Freeze{{Units: []string{"mid"}, Until: "2999-12-31", Reason: "holidays"}}
	pf, path := filledPlan(t, m)
	if w := strings.Join(pf.Units[1].Warnings, ";"); !strings.Contains(w, "frozen until 2999-12-31 holidays") {
		t.Errorf("mid's plan warnings = %q", w)
	}
	err := Apply(m, pf, ApplyOptions{Out: &strings.Builder{}, IgnoreWindow: true})
	if err == nil || !strings.Contains(err.Error(), "mid is frozen until 2999-12-31 (holidays)") {
		t.Fatalf("err = %v", err)
	}
	if got := statuses(t, path); got != "base=done mid=pending" {
		t.Errorf("statuses = %s", got)
	}
}

func TestApplyMaxReleases(t *testing.T) {
	m, _, _, _ := applyFixture(t)
	pf, path := filledPlan(t, m)
	out := &strings.Builder{}
	must(t, Apply(m, pf, ApplyOptions{Out: out, MaxReleases: 1}))
	if got := statuses(t, path); got != "base=done mid=pending" {
		t.Errorf("after the first run, statuses = %s", got)
	}
	if !strings.Contains(out.String(), "stopped after 1 release (--max-releases)") {
		t.Errorf("output has no stop note:\n%s", out)
	}
	pf, _ = LoadPlanFile(path)
	must(t, Apply(m, pf, ApplyOptions{Out: &strings.Builder{}, MaxReleases: 1}))
	if got := statuses(t, path); got != "base=done mid=done" {
		t.Errorf("after the rerun, statuses = %s", got)
	}
}

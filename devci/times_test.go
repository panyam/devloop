package devci

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestRunStampsStepLines(t *testing.T) {
	f := newFixture(t)
	script := "#!/bin/sh\necho \"fake local-ci $*\"\necho \"ci: a start\"\nsleep 0.6\necho \"ci: a pass, 1s\"\necho noise\necho \"ci: b start\"\nsleep 0.3\necho \"ci: b FAIL, 0s\" >&2\nexit 1\n"
	if err := os.WriteFile(f.runner, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	j := waitFor(t, q, f.enqueue(q, f.commit("feature", map[string]string{"code": "0"}), "feature").ID, Failed)

	b, err := os.ReadFile(timesPath(j.Log))
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	var at []int64
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		ms, line, _ := strings.Cut(l, " ")
		n, err := strconv.ParseInt(ms, 10, 64)
		if err != nil {
			t.Fatalf("times line %q", l)
		}
		at, lines = append(at, n), append(lines, line)
	}
	want := []string{"ci: a start", "ci: a pass, 1s", "ci: b start", "ci: b FAIL, 0s"}
	if strings.Join(lines, "|") != strings.Join(want, "|") {
		t.Fatalf("stamped %q, want %q", lines, want)
	}
	if d := at[1] - at[0]; d < 450 || d > 1500 {
		t.Errorf("a took %dms by its stamps, want about 600", d)
	}
	if at[0] < j.Started.UnixMilli()-50 || at[3] > j.Finished.UnixMilli()+50 {
		t.Errorf("stamps %v fall outside the run, %v to %v", at, j.Started.UnixMilli(), j.Finished.UnixMilli())
	}
}

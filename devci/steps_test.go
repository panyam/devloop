package devci

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSteps(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "run.log")
	os.WriteFile(log, []byte(`local-ci: make ci at abc
ci: workflows pass, workflows only run make ci-<group>
noise ci: not-a-step pass
ci: test FAIL, 12s. Log: /tmp/x/test.log
ci: test FAIL, 12s. Log: /tmp/x/test.log
ci: zap PASS: report only
ci: lint fail
`+"ci: crlf pass, 1s\r\n"), 0o644)
	art := filepath.Join(dir, "art")
	os.MkdirAll(art, 0o755)
	os.WriteFile(filepath.Join(art, "test.log"), []byte("x"), 0o644)

	got := Steps(Job{Log: log, Artifacts: art})
	want := []Step{
		{Name: "workflows", Passed: true, Details: "workflows only run make ci-<group>"},
		{Name: "test", Passed: false, Details: "12s. Log: /tmp/x/test.log", Log: "test.log", Duration: "12s"},
		{Name: "zap", Passed: true, Details: "report only"},
		{Name: "lint", Passed: false},
		{Name: "crlf", Passed: true, Details: "1s", Duration: "1s"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Steps =\n%+v\nwant\n%+v", got, want)
	}
	if p, f := countSteps(got); p != 3 || f != 2 {
		t.Errorf("countSteps = %d, %d; want 3, 2", p, f)
	}
	if Steps(Job{Log: filepath.Join(dir, "missing")}) != nil {
		t.Error("a missing log has steps")
	}
}

func TestStepsFromStartLines(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "run.log")
	os.WriteFile(log, []byte(`ci: lint start
ci: test start
ci: lint pass, 2s
ci: example-tests start
`), 0o644)
	art := filepath.Join(dir, "art")
	os.MkdirAll(art, 0o755)
	os.WriteFile(filepath.Join(art, "test.log"), []byte("so far"), 0o644)

	running := Steps(Job{Log: log, Artifacts: art, State: Running})
	want := []Step{
		{Name: "lint", Passed: true, Details: "2s", Duration: "2s"},
		{Name: "test", Running: true, Log: "test.log"},
		{Name: "example-tests", Running: true},
	}
	if !reflect.DeepEqual(running, want) {
		t.Errorf("a running job's steps =\n%+v\nwant\n%+v", running, want)
	}
	if p, f := countSteps(running); p != 1 || f != 0 {
		t.Errorf("countSteps on a running job = %d, %d; want 1, 0", p, f)
	}

	done := Steps(Job{Log: log, Artifacts: art, State: Failed})
	want = []Step{
		{Name: "lint", Passed: true, Details: "2s", Duration: "2s"},
		{Name: "test", Details: "did not finish", Log: "test.log"},
		{Name: "example-tests", Details: "did not finish"},
	}
	if !reflect.DeepEqual(done, want) {
		t.Errorf("a finished job's steps =\n%+v\nwant\n%+v", done, want)
	}
	if p, f := countSteps(done); p != 1 || f != 2 {
		t.Errorf("countSteps on a finished job = %d, %d; want 1, 2", p, f)
	}
}

func TestStepsReadTheirTimes(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "1-abc.log")
	os.WriteFile(log, []byte("ci: a start\nci: a pass, 2s\nci: b start\n"), 0o644)
	os.WriteFile(timesPath(log), []byte("1000 ci: a start\n3000 ci: a pass, 2s\n3100 ci: b start\n"), 0o644)
	ms := time.UnixMilli
	got := Steps(Job{Log: log, State: Running})
	want := []Step{
		{Name: "a", Passed: true, Details: "2s", Duration: "2s", Started: ms(1000), Ended: ms(3000)},
		{Name: "b", Running: true, Started: ms(3100)},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Steps =\n%+v\nwant\n%+v", got, want)
	}
	b, _ := json.Marshal(Step{Name: "c"})
	if strings.Contains(string(b), "started") || strings.Contains(string(b), "ended") {
		t.Errorf("a step with no times marshals as %s", b)
	}
}

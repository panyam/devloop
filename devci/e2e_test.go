package devci

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestHookToRun pushes through the real pre-push hook, which hands the commit to the daemon,
// which runs the real local-ci.sh in a worktree.
func TestHookToRun(t *testing.T) {
	for _, tool := range []string{"jq", "curl", "make"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("needs %s", tool)
		}
	}
	t.Setenv("LOCAL_CI_NO_STATUS", "1")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	here, err := filepath.Abs(filepath.Join("testdata", "hook"))
	if err != nil {
		t.Fatal(err)
	}
	q := f.queue(ctx, Options{RunnerRoots: []string{here}})
	srv := httptest.NewServer(Handler(q))
	defer srv.Close()

	sha := f.commit("feature", map[string]string{"Makefile": "ci:\n\t@echo e2e-ran\n"})
	hook := filepath.Join(here, "pre-push")
	cmd := exec.Command(hook, "origin", "url")
	cmd.Dir = f.clone
	cmd.Stdin = strings.NewReader("refs/heads/feature " + sha + " refs/heads/feature 0000000000000000000000000000000000000000\n")
	cmd.Env = append(os.Environ(), "CI_MODE=local", "LOCAL_CI_SERVE="+srv.URL)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "queued "+short(sha)) {
		t.Fatalf("hook: %v\n%s", err, out)
	}

	jobs := q.Jobs()
	if len(jobs) != 1 {
		t.Fatalf("%d jobs, want 1", len(jobs))
	}
	j := waitFor(t, q, jobs[0].ID, Passed)
	log, _ := os.ReadFile(j.Log)
	if !strings.Contains(string(log), "e2e-ran") || !strings.Contains(string(log), "make ci passed") {
		t.Errorf("log lacks the run:\n%s", log)
	}
}

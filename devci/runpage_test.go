package devci

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
)

// getRunPage runs a job with the fixture's runner, which exits with code, and returns its page.
func getRunPage(t *testing.T, code string) (Job, string) {
	t.Helper()
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	q := f.queue(ctx, Options{})
	// Cleanups run last first, so this cancel runs before the queue's Wait.
	t.Cleanup(cancel)
	sha := f.commit("feature", map[string]string{"code": code})
	j := waitFor(t, q, f.enqueue(q, sha, "feature").ID, Passed, Failed)
	srv := httptest.NewServer(Handler(q))
	t.Cleanup(srv.Close)
	resp, err := http.Get(fmt.Sprintf("%s/runs/%d", srv.URL, j.ID))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return j, string(b)
}

func nodeCheck(t *testing.T, file string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("needs node")
	}
	if out, err := exec.Command(node, "--check", file).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", file, err, out)
	}
}

func TestRunJSParses(t *testing.T) { nodeCheck(t, "run.js") }

func TestRunPageScript(t *testing.T) {
	j, page := getRunPage(t, "0")
	for _, want := range []string{fmt.Sprintf(`<body data-run="%d" data-done="1">`, j.ID), "const RUN = document.body.dataset.run;"} {
		if !strings.Contains(page, want) {
			t.Errorf("run page lacks %q", want)
		}
	}
}

func TestLogViewJS(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("needs node")
	}
	if out, err := exec.Command(node, "--test", "logview.test.js").CombinedOutput(); err != nil {
		t.Fatalf("logview.test.js: %v\n%s", err, out)
	}
}

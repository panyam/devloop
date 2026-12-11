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
	for _, want := range []string{fmt.Sprintf(`<body data-run="%d" data-done="1" data-started="%d" data-finished="%d">`, j.ID, j.Started.UnixMilli(), j.Finished.UnixMilli()), "const RUN = document.body.dataset.run;"} {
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

func TestTimelineJS(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("needs node")
	}
	if out, err := exec.Command(node, "--test", "timeline.test.js").CombinedOutput(); err != nil {
		t.Fatalf("timeline.test.js: %v\n%s", err, out)
	}
}

func TestRunPageSidebar(t *testing.T) {
	_, page := getRunPage(t, "0")
	for _, want := range []string{
		`<a href="#summary" data-pane="summary">Summary</a>`,
		`<a href="#output" data-pane="output">Run output</a>`,
		`<a href="#build" data-pane="step" data-step="build" data-log="build.log" data-details="1s" class="passed" title="build"><span class="mark">✓</span><span class="nm">build</span><span class="dur">1s</span></a>`,
		`<section id="pane-output" hidden>`,
		`<pre id="log"></pre></section>`,
		`<section id="pane-step" hidden>`,
		"function logRows(",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("run page lacks %q", want)
		}
	}
	if strings.Contains(page, "Last 40 lines") {
		t.Error("run page still has the failed steps' tails")
	}
}

func TestRunPageFailedStep(t *testing.T) {
	var b strings.Builder
	v := &runView{Job: Job{ID: 3, State: Failed}, Steps: []Step{
		{Name: "versions", Passed: true, Details: "1s", Duration: "1s"},
		{Name: "go", Passed: false, Details: "29s. Log: /x/go.log", Log: "go.log", Duration: "29s"},
		{Name: "lint", Passed: false},
	}}
	if err := runPage.Execute(&b, v); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`data-step="go" data-log="go.log" data-details="29s. Log: /x/go.log" class="failed" title="go"><span class="mark">✗</span><span class="nm">go</span><span class="dur">29s</span>`,
		`data-step="lint" data-log="" data-details="" class="failed" title="lint"><span class="mark">✗</span><span class="nm">lint</span><span class="dur"></span>`,
		`<span id="state" class="failed">failed</span>`,
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("failed run page lacks %q", want)
		}
	}
}

func TestRunPageMarksARunningStep(t *testing.T) {
	var b strings.Builder
	v := &runView{Job: Job{ID: 7, State: Running}, Steps: []Step{{Name: "lint", Passed: true}, {Name: "test", Running: true}}}
	if err := runPage.Execute(&b, v); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`data-step="test" data-log="" data-details="" class="running" title="test"><span class="mark">●</span>`,
		`<td class="running">running</td>`,
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("run page lacks %q", want)
		}
	}
}

func TestRunPageHasTheRunsTimes(t *testing.T) {
	j, page := getRunPage(t, "0")
	for _, want := range []string{
		fmt.Sprintf(` data-started="%d" data-finished="%d">`, j.Started.UnixMilli(), j.Finished.UnixMilli()),
		`<div id="timeline-wrap" hidden><h2>Timeline</h2><div id="timeline"></div></div>`,
		"function timelineHTML(",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("run page lacks %q", want)
		}
	}
}

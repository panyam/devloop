package devci

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHTTP(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	srv := httptest.NewServer(Handler(q))
	defer srv.Close()

	get := func(path, accept string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest("GET", srv.URL+path, nil)
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	if code, body := get("/health", ""); code != 200 || body != "ok\n" {
		t.Fatalf("/health = %d %q", code, body)
	}

	sha := f.commit("feature", map[string]string{"code": "0"})
	body, _ := json.Marshal(Request{Dir: f.clone, Repo: "panyam/fake", SHA: sha, Branch: "feature", Runner: f.runner})
	resp, err := http.Post(srv.URL+"/enqueue", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var j Job
	json.NewDecoder(resp.Body).Decode(&j)
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted || j.ID == 0 || j.SHA != sha {
		t.Fatalf("/enqueue = %d %+v", resp.StatusCode, j)
	}

	// The stream follows the log until the job is done, so it returns once the run passes.
	code, stream := get(fmt.Sprintf("/runs/%d/log", j.ID), "text/event-stream")
	if code != 200 || !strings.Contains(stream, "--sha "+sha) || !strings.HasSuffix(stream, "event: done\ndata: passed\n\n") {
		t.Errorf("log stream = %d %q", code, stream)
	}
	if _, text := get(fmt.Sprintf("/runs/%d/log", j.ID), ""); !strings.Contains(text, "--sha "+sha) {
		t.Errorf("log = %q, want the runner's line", text)
	}

	var jobs []Job
	_, list := get("/runs", "")
	json.Unmarshal([]byte(list), &jobs)
	if len(jobs) != 1 || jobs[0].State != Passed {
		t.Errorf("/runs = %s", list)
	}
	if _, page := get("/", ""); !strings.Contains(page, "panyam/fake") || !strings.Contains(page, short(sha)) {
		t.Errorf("dashboard lacks the run: %s", page)
	}
	_, runList := get("/", "")
	for _, want := range []string{`<input id="filter"`, `<th data-col="queued" data-num>Queued</th>`, `<span class="pill passed">passed</span>`, `<span id="count">1 run</span>`, "s ago</td>"} {
		if !strings.Contains(runList, want) {
			t.Errorf("the run list lacks %q", want)
		}
	}
	if _, page := get(fmt.Sprintf("/runs/%d", j.ID), ""); !strings.Contains(page, `class="passed"`) {
		t.Errorf("run page lacks its state: %s", page)
	}
	if _, steps := get(fmt.Sprintf("/runs/%d/steps", j.ID), ""); !strings.Contains(steps, `"name":"build","passed":true,"details":"1s","log":"build.log"`) {
		t.Errorf("/steps = %s", steps)
	}
	if _, list := get(fmt.Sprintf("/runs/%d/files", j.ID), ""); !strings.Contains(list, `{"path":"build.log","size":6}`) {
		t.Errorf("/files = %s", list)
	}
	if code, body := get(fmt.Sprintf("/runs/%d/files/build.log", j.ID), ""); code != 200 || body != "built\n" {
		t.Errorf("/files/build.log = %d %q", code, body)
	}
	done, _ := q.Job(j.ID)
	secret := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(secret, []byte("secret"), 0o644)
	os.Symlink(secret, filepath.Join(done.Artifacts, "escape"))
	for _, p := range []string{"escape", "../../state.json", "..%2f..%2fstate.json"} {
		if code, body := get(fmt.Sprintf("/runs/%d/files/%s", j.ID, p), ""); code == 200 && (strings.Contains(body, "secret") || strings.Contains(body, `"state"`)) {
			t.Errorf("/files/%s served a file outside the folder: %q", p, body)
		}
	}
	if _, page := get(fmt.Sprintf("/runs/%d", j.ID), ""); !strings.Contains(page, `href="#build">build</a>`) || !strings.Contains(page, `href="/runs/1/files/build.log">build.log</a>`) || !strings.Contains(page, "build.log</a> (6 bytes)") {
		t.Errorf("run page lacks the step or the artifact: %s", page)
	}
	if _, page := get("/?repo=panyam/fake", ""); !strings.Contains(page, short(sha)) || !strings.Contains(page, "1 passed") {
		t.Errorf("filtered list lacks the run or its steps: %s", page)
	}
	if _, page := get("/?repo=panyam/other", ""); strings.Contains(page, short(sha)) {
		t.Errorf("another repo's list shows the run: %s", page)
	}
	if _, page := get(fmt.Sprintf("/runs/%d", j.ID), ""); !strings.Contains(page, `href="https://github.com/panyam/fake/pull/7">#7 a change</a>`) || !strings.Contains(page, `>CodeQL</a></td><td class="check-success">success`) {
		t.Errorf("run page lacks the PR or GitHub's checks: %s", page)
	}
	if _, page := get("/", ""); !strings.Contains(page, `title="a change">#7</a>`) {
		t.Errorf("list lacks the PR: %s", page)
	}
	if code, _ := get("/runs/99", ""); code != 404 {
		t.Errorf("/runs/99 = %d, want 404", code)
	}

	resp, err = http.Post(srv.URL+"/enqueue", "text/plain", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("/enqueue as text/plain = %d, want 415", resp.StatusCode)
	}

	for host, want := range map[string]int{"localci:7317": 200, "local-ci:7317": 200, "localhost": 200, "LocalCI": 200, "[::1]:7317": 200, "evil.example": 421, "evil.example:7317": 421} {
		req, _ := http.NewRequest("GET", srv.URL+"/health", nil)
		req.Host = host
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("Host %s = %d, want %d", host, resp.StatusCode, want)
		}
	}

	resp, err = http.Post(srv.URL+"/enqueue", "application/json", strings.NewReader(`{"repo":"panyam/fake"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("/enqueue without dir = %d, want 400", resp.StatusCode)
	}
}

func TestHTTPRepos(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	srv := httptest.NewServer(Handler(q))
	defer srv.Close()
	known(t, f, q)
	q.skip(Request{Dir: t.TempDir() + "/gone", Repo: "panyam/gone", SHA: f.commit("main", map[string]string{"n": "1"}), Kind: KindMain}, "test")
	q.Scan()

	get := func(path string) string {
		t.Helper()
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("%s = %d %s", path, resp.StatusCode, b)
		}
		return string(b)
	}

	page := get("/")
	for _, want := range []string{"Watching no repos yet. Open Repos below", `<details id="repos">`, "CI_MODE isn&#39;t set on GitHub", "devci has no clone of it yet", "keeps the newest 500 finished runs"} {
		if !strings.Contains(page, want) {
			t.Errorf("/ lacks %q", want)
		}
	}
	if page := get("/?repo=panyam/gone"); strings.Contains(page, "CI_MODE isn&#39;t set") || !strings.Contains(page, "devci has no clone of it yet") {
		t.Error("?repo= didn't filter the Repos table")
	}

	var repos []RepoStatus
	if err := json.Unmarshal([]byte(get("/repos")), &repos); err != nil || len(repos) != 2 || repos[1].Repo != "panyam/fake" || repos[1].Why == "" {
		t.Errorf("/repos = %+v, %v", repos, err)
	}
}

// A step's log streams while the step runs, and the stream ends at the step's result line, not
// at the end of the run.
func TestHTTPFollowsAStepLog(t *testing.T) {
	f := newFixture(t)
	gate := t.TempDir()
	script := fmt.Sprintf(`#!/bin/sh
echo "ci: slow start"
echo one >"$LOCAL_CI_ARTIFACTS/slow.log"
while [ ! -f %[1]s/step ]; do sleep 0.05; done
echo two >>"$LOCAL_CI_ARTIFACTS/slow.log"
echo "ci: slow pass, 1s"
while [ ! -f %[1]s/run ]; do sleep 0.05; done
`, gate)
	if err := os.WriteFile(f.runner, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	srv := httptest.NewServer(Handler(q))
	defer srv.Close()
	id := f.enqueue(q, f.commit("feature", map[string]string{"code": "0"}), "feature").ID
	defer os.WriteFile(filepath.Join(gate, "run"), nil, 0o644)

	deadline := time.Now().Add(10 * time.Second)
	for {
		j, _ := q.Job(id)
		if s := Steps(j); len(s) == 1 && s[0].Running && s[0].Log == "slow.log" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("step slow never ran: %+v", j)
		}
		time.Sleep(20 * time.Millisecond)
	}

	req, _ := http.NewRequest("GET", fmt.Sprintf("%s/runs/%d/files/slow.log", srv.URL, id), nil)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("Content-Type = %q", ct)
	}
	rd := bufio.NewReader(resp.Body)
	if line, err := rd.ReadString('\n'); err != nil || line != "data: one\n" {
		t.Fatalf("first line = %q, %v", line, err)
	}
	os.WriteFile(filepath.Join(gate, "step"), nil, 0o644)
	rest, _ := io.ReadAll(rd)
	if want := "\ndata: two\n\nevent: done\ndata: passed\n\n"; string(rest) != want {
		t.Errorf("rest of the stream = %q, want %q", rest, want)
	}
	if j, _ := q.Job(id); j.Done() {
		t.Errorf("the stream waited for the run to end: %s", j.State)
	}
}

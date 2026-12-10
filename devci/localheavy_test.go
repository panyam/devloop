package devci

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// heavyPinned records its arguments and the variables that keep a heavy run off the light run's
// PR comment and report, then sleeps for the commit's heavy-sleep file.
const heavyPinned = "#!/bin/sh\necho \"pinned $* comment=$LOCAL_CI_NO_COMMENT report=$LOCAL_CI_NO_REPORT\" >>\"$PINNED_LOG\"\n[ -f sarif ] && mkdir -p \"$LOCAL_CI_ARTIFACTS/codeql\" && echo '{}' >\"$LOCAL_CI_ARTIFACTS/codeql/go.sarif\"\n[ -f heavy-sleep ] && sleep \"$(cat heavy-sleep)\"\nexit \"$(cat code)\"\n"

func TestRunHeavyHere(t *testing.T) {
	f := newFixture(t)
	log := t.TempDir() + "/pinned.log"
	t.Setenv("PINNED_LOG", log)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	sha := f.commit("feature", map[string]string{"code": "0", "scripts/local-ci": heavyPinned, "Makefile": "ci-heavy:\n\t@true\n"})
	light := waitFor(t, q, f.enqueue(q, sha, "feature").ID, Passed)

	h, err := q.RunHeavyHere(light.ID)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := q.RunHeavyHere(light.ID)
	if again.ID != h.ID {
		t.Errorf("a second click queued run %d beside %d", again.ID, h.ID)
	}
	waitFor(t, q, h.ID, Passed)
	b, _ := os.ReadFile(log)
	if got := strings.TrimSpace(string(b)); got != "pinned local-ci --sha "+sha+" --branch feature --target ci-heavy --context ci/local-heavy comment=1 report=1" {
		t.Errorf("heavy run called %q", got)
	}
	if !strings.Contains(f.gh.posted(), short(sha)+" ci/local-heavy pending queued on testhost") {
		t.Errorf("no ci/local-heavy pending: %s", f.gh.posted())
	}
	if _, err := q.RunHeavyHere(h.ID); err == nil {
		t.Error("a heavy run started another heavy run")
	}

	bare := f.commit("other", map[string]string{"code": "0", "scripts/local-ci": heavyPinned, "Makefile": "ci:\n\t@true\n"})
	plain := waitFor(t, q, f.enqueue(q, bare, "other").ID, Passed)
	nh, _ := q.RunHeavyHere(plain.ID)
	if got := waitFor(t, q, nh.ID, Errored); !strings.Contains(got.Err, "has no make ci-heavy") {
		t.Errorf("a commit without ci-heavy: %q", got.Err)
	}
}

func TestHeavyLaneRunsOneAtATime(t *testing.T) {
	f := newFixture(t)
	t.Setenv("PINNED_LOG", t.TempDir()+"/pinned.log")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	files := map[string]string{"code": "0", "scripts/local-ci": heavyPinned, "Makefile": "ci-heavy:\n\t@true\n", "heavy-sleep": "1"}
	a := waitFor(t, q, f.enqueue(q, f.commit("a", files), "a").ID, Passed)
	b := waitFor(t, q, f.enqueue(q, f.commit("b", files), "b").ID, Passed)

	ha, _ := q.RunHeavyHere(a.ID)
	waitFor(t, q, ha.ID, Running)
	hb, _ := q.RunHeavyHere(b.ID)
	if got := waitFor(t, q, hb.ID, Queued, Running); got.State != Queued {
		t.Errorf("a second heavy run started beside the first")
	}
	light := f.enqueue(q, f.commit("c", map[string]string{"code": "0"}), "c")
	waitFor(t, q, light.ID, Passed)
	if j, _ := q.Job(ha.ID); j.State != Running {
		t.Errorf("the light run waited for the heavy lane (heavy is %s)", j.State)
	}
	waitFor(t, q, hb.ID, Passed)
}

func TestHeavyUploadsSARIF(t *testing.T) {
	f := newFixture(t)
	t.Setenv("PINNED_LOG", t.TempDir()+"/pinned.log")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	sha := f.commit("main", map[string]string{"code": "0", "sarif": "", "scripts/local-ci": heavyPinned, "Makefile": "ci-heavy:\n\t@true\n"})
	light := waitFor(t, q, f.enqueue(q, sha, "main").ID, Passed)
	h, _ := q.RunHeavyHere(light.ID)
	waitFor(t, q, h.ID, Passed)
	got, _ := q.Job(h.ID)
	if strings.Join(got.SARIF, ",") != "codeql/go.sarif" || got.SARIFErr != "" {
		t.Errorf("SARIF = %v, err %q", got.SARIF, got.SARIFErr)
	}
	if strings.Join(f.gh.sarifs, ",") != short(sha)+" refs/heads/main go.sarif" {
		t.Errorf("uploads = %v", f.gh.sarifs)
	}
	if light, _ := q.Job(light.ID); light.SARIF != nil {
		t.Error("a light run uploaded SARIF")
	}
}

func TestHeavyLocalEndpoint(t *testing.T) {
	f := newFixture(t)
	t.Setenv("PINNED_LOG", t.TempDir()+"/pinned.log")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	srv := httptest.NewServer(Handler(q))
	defer srv.Close()
	sha := f.commit("main", map[string]string{"code": "0", "sarif": "", "scripts/local-ci": heavyPinned, "Makefile": "ci-heavy:\n\t@true\n"})
	light := waitFor(t, q, f.enqueue(q, sha, "main").ID, Passed)

	post := func(ct string) (int, map[string]any) {
		resp, err := http.Post(fmt.Sprintf("%s/runs/%d/heavy-local", srv.URL, light.ID), ct, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var m map[string]any
		json.NewDecoder(resp.Body).Decode(&m)
		return resp.StatusCode, m
	}
	if code, _ := post("text/plain"); code != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain = %d, want 415", code)
	}
	code, body := post("application/json")
	id, _ := body["id"].(float64)
	if code != 200 || id == 0 {
		t.Fatalf("heavy-local = %d %v", code, body)
	}
	waitFor(t, q, int(id), Passed)
	get := func(path string) string {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	if page := get(fmt.Sprintf("/runs/%d", light.ID)); !strings.Contains(page, `id="heavy-local"`) || !strings.Contains(page, fmt.Sprintf(`Heavy run <a href="/runs/%d">#%d</a> <span class="passed">passed`, int(id), int(id))) {
		t.Errorf("the light run's page lacks the button or its heavy run: %s", page)
	}
	if page := get(fmt.Sprintf("/runs/%d", int(id))); !strings.Contains(page, "A heavy run") || !strings.Contains(page, "Uploaded to code scanning: <code>codeql/go.sarif</code>") || strings.Contains(page, `id="heavy-local"`) {
		t.Errorf("the heavy run's page: %s", page)
	}
}

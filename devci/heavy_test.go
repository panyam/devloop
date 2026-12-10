package devci

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHeavyWorkflow(t *testing.T) {
	for _, c := range []struct {
		name, body    string
		ok, publishes bool
		title         string
	}{
		{"block", "name: CodeQL\non:\n  release:\n    types: [published]\n  workflow_dispatch:\njobs:\n  a:\n", true, false, "CodeQL"},
		{"flow", "on: [release, workflow_dispatch]\n", true, false, "x"},
		{"quoted on", "\"on\":\n  release:\n  workflow_dispatch:\n", true, false, "x"},
		{"no dispatch", "on:\n  release:\n", false, false, "x"},
		{"push only", "on:\n  push:\n  workflow_dispatch:\n", false, false, "x"},
		{"a job named release", "on:\n  push:\n  workflow_dispatch:\njobs:\n  release:\n", false, false, "x"},
		{"pages", "name: docs\non:\n  release:\n  workflow_dispatch:\npermissions:\n  pages: write\n", true, true, "docs"},
		{"image push", "on:\n  release:\n  workflow_dispatch:\njobs:\n  b:\n    steps:\n      - uses: docker/build-push-action@x\n        with:\n          push: true\n", true, true, "x"},
		{"image build only", "on:\n  release:\n  workflow_dispatch:\njobs:\n  b:\n    steps:\n      - uses: docker/build-push-action@x\n        with:\n          push: false\n", true, false, "x"},
		{"npm", "on:\n  release:\n  workflow_dispatch:\njobs:\n  p:\n    steps:\n      - run: npm publish\n", true, true, "x"},
	} {
		w, ok := heavyWorkflow("x.yml", c.body)
		if ok != c.ok || (ok && (w.Publishes != c.publishes || w.Name != c.title)) {
			t.Errorf("%s: got %+v %v, want ok=%v publishes=%v name=%s", c.name, w, ok, c.ok, c.publishes, c.title)
		}
	}
}

func TestHeavyEndpoints(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	srv := httptest.NewServer(Handler(q))
	defer srv.Close()
	sha := f.commit("main", map[string]string{
		"code":                         "0",
		".github/workflows/codeql.yml": "name: CodeQL\non:\n  release:\n  workflow_dispatch:\n",
		".github/workflows/docs.yml":   "name: docs\non:\n  release:\n  workflow_dispatch:\npermissions:\n  pages: write\n",
		".github/workflows/ci.yml":     "name: CI\non:\n  push:\n",
	})
	f.gh.heads["main"] = sha
	j := waitFor(t, q, f.enqueue(q, sha, "main").ID, Passed)

	resp, err := http.Get(fmt.Sprintf("%s/runs/%d/heavy", srv.URL, j.ID))
	if err != nil {
		t.Fatal(err)
	}
	var h Heavy
	json.NewDecoder(resp.Body).Decode(&h)
	resp.Body.Close()
	if h.Moved || len(h.Workflows) != 2 || h.Workflows[0].File != "codeql.yml" || h.Workflows[0].Publishes || !h.Workflows[1].Publishes {
		t.Fatalf("heavy = %+v", h)
	}

	post := func(ct, body string) (int, string) {
		t.Helper()
		resp, err := http.Post(fmt.Sprintf("%s/runs/%d/heavy", srv.URL, j.ID), ct, bytes.NewReader([]byte(body)))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, body := post("application/json", `{"workflows":["codeql.yml"]}`); code != 200 || !strings.Contains(body, "codeql.yml") {
		t.Errorf("dispatch = %d %s", code, body)
	}
	if code, _ := post("application/json", `{"workflows":["ci.yml"]}`); code != 400 {
		t.Errorf("dispatching a non-release workflow = %d, want 400", code)
	}
	if code, _ := post("text/plain", `{"workflows":["codeql.yml"]}`); code != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain = %d, want 415", code)
	}
	if got := strings.Join(f.gh.dispatched, ","); got != "codeql.yml main" {
		t.Errorf("dispatched %q, want only codeql.yml on main", got)
	}

	f.gh.heads["main"] = "0000000000000000000000000000000000000001"
	h, err = q.Heavy(j)
	if err != nil || !h.Moved {
		t.Errorf("after main moved: %+v %v, want moved", h, err)
	}
	if _, err := q.Heavy(Job{Request: Request{Dir: f.clone, SHA: sha}}); err == nil {
		t.Error("a run with no branch offered heavy checks")
	}
}

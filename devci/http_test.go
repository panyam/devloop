package serve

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
	if _, page := get(fmt.Sprintf("/runs/%d", j.ID), ""); !strings.Contains(page, `class="passed"`) {
		t.Errorf("run page lacks its state: %s", page)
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

package devci

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOpenPR(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	f.gh.noPRs = true
	srv := httptest.NewServer(Handler(q))
	defer srv.Close()
	get := func(path string) string {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	post := func(id int) (int, map[string]any) {
		resp, err := http.Post(fmt.Sprintf("%s/runs/%d/open-pr", srv.URL, id), "application/json", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var m map[string]any
		json.NewDecoder(resp.Body).Decode(&m)
		return resp.StatusCode, m
	}

	run(t, f.clone, "git", "checkout", "-q", "-B", "feature")
	run(t, f.clone, "git", "commit", "-q", "--allow-empty", "-m", "Add a widget", "-m", "It renders the thing.")
	branchRun := waitFor(t, q, f.enqueue(q, run(t, f.clone, "git", "rev-parse", "HEAD"), "feature").ID, Passed)
	branchRun = waitLinked(t, q, branchRun.ID)
	mainRun := waitFor(t, q, f.enqueue(q, f.commit("main", map[string]string{"code": "0"}), "main").ID, Passed)

	list := get("/")
	for _, want := range []string{
		`<span id="chips">`, `<button data-f="nopr">No PR</button>`,
		fmt.Sprintf(`<button class="open-pr" data-id="%d">Open PR</button>`, branchRun.ID),
	} {
		if !strings.Contains(list, want) {
			t.Errorf("the list lacks %q", want)
		}
	}
	onDefault := get("/?f=default")
	if !strings.Contains(onDefault, fmt.Sprintf(`<a href="/runs/%d">`, mainRun.ID)) || strings.Contains(onDefault, fmt.Sprintf(`<a href="/runs/%d">`, branchRun.ID)) {
		t.Errorf("the default branch chip should keep run %d and drop run %d", mainRun.ID, branchRun.ID)
	}
	if strings.Contains(list, fmt.Sprintf(`data-id="%d">Open PR`, mainRun.ID)) {
		t.Error("a run on the default branch offers Open PR")
	}
	if page := get(fmt.Sprintf("/runs/%d", branchRun.ID)); !strings.Contains(page, `<button id="open-pr">Open PR</button>`) {
		t.Error("the branch run's page lacks Open PR")
	}

	if code, _ := post(mainRun.ID); code != http.StatusBadRequest {
		t.Errorf("opening a PR for the default branch = %d, want 400", code)
	}
	code, pr := post(branchRun.ID)
	if code != 200 || pr["number"] != float64(7) {
		t.Fatalf("open-pr = %d %v", code, pr)
	}
	if got := strings.Join(f.gh.opened, ","); got != "feature -> main: Add a widget | It renders the thing." {
		t.Errorf("opened %q", got)
	}
	if code, body := post(branchRun.ID); code != http.StatusBadRequest || !strings.Contains(fmt.Sprint(body["error"]), "already in #7") {
		t.Errorf("a second open-pr = %d %v, want refused", code, body)
	}
	if strings.Contains(get("/"), fmt.Sprintf(`data-id="%d">Open PR`, branchRun.ID)) {
		t.Error("the row still offers Open PR after the PR exists")
	}
}

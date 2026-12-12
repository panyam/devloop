package devci

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func histJob(id int, repo string, finished time.Time) Job {
	return Job{Request: Request{Repo: repo, Branch: "main"}, ID: id, State: Passed, Finished: finished}
}

func TestHistoryRecordsRunsAndMedians(t *testing.T) {
	h, err := openHistory(filepath.Join(t.TempDir(), "runs.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	now := time.Now()
	for i, d := range []string{"10s", "30s", "20s", "1m0s"} {
		steps := []Step{{Name: "test", Passed: true, Duration: d}, {Name: "lint", Passed: false, Duration: "1s"}}
		if err := h.Record(histJob(i+1, "o/a", now), steps); err != nil {
			t.Fatal(err)
		}
	}
	h.Record(histJob(5, "o/b", now), []Step{{Name: "test", Passed: true, Duration: "99s"}})
	// A step with only the sidecar's times.
	h.Record(histJob(6, "o/a", now), []Step{{Name: "test", Passed: true, Started: now, Ended: now.Add(40 * time.Second)}})

	for _, c := range []struct {
		step   string
		before int
		ms     int64
		of     int
	}{
		{"test", 4, 20000, 3}, // 10s 30s 20s
		{"test", 5, 25000, 4}, // 10s 30s 20s 60s
		{"test", 7, 30000, 5}, // with run 6's 40s, not o/b's 99s
		{"lint", 7, 0, 0},     // never passed
		{"build", 7, 0, 0},
	} {
		ms, of, err := h.Median("o/a", c.step, c.before)
		if err != nil || ms != c.ms || of != c.of {
			t.Errorf("Median(%s before %d) = %d of %d, %v; want %d of %d", c.step, c.before, ms, of, err, c.ms, c.of)
		}
	}
	// Recording a run again replaces it.
	h.Record(histJob(6, "o/a", now), []Step{{Name: "test", Passed: true, Duration: "10s"}})
	if ms, of, _ := h.Median("o/a", "test", 7); ms != 20000 || of != 5 {
		t.Errorf("after re-recording run 6, median = %d of %d; want 20000 of 5", ms, of)
	}
	if id, _ := h.MaxID(); id != 6 {
		t.Errorf("MaxID = %d", id)
	}
}

func TestHistoryPrunesByAge(t *testing.T) {
	h, _ := openHistory(filepath.Join(t.TempDir(), "runs.db"), nil)
	defer h.Close()
	now := time.Now()
	h.Record(histJob(1, "o/a", now.Add(-200*24*time.Hour)), []Step{{Name: "test", Passed: true, Duration: "1s"}})
	h.Record(histJob(2, "o/a", now), []Step{{Name: "test", Passed: true, Duration: "3s"}})
	if err := h.Prune(now.Add(-180 * 24 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if ms, of, _ := h.Median("o/a", "test", 3); ms != 3000 || of != 1 {
		t.Errorf("after pruning, median = %d of %d; want 3000 of 1", ms, of)
	}
	var n int
	h.db.QueryRow(`SELECT count(*) FROM steps`).Scan(&n)
	if n != 1 {
		t.Errorf("%d step rows left, want 1", n)
	}
}

func TestHistorySeedsAndRecovers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "runs.db")
	log := filepath.Join(dir, "1-abc.log")
	os.WriteFile(log, []byte("ci: test pass, 7s\n"), 0o644)
	seed := []Job{{Request: Request{Repo: "o/a"}, ID: 1, State: Passed, Log: log, Finished: time.Now()}, {ID: 2, State: Running}}

	check := func(name string) {
		t.Helper()
		h, err := openHistory(path, seed)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		defer h.Close()
		if ms, of, _ := h.Median("o/a", "test", 9); ms != 7000 || of != 1 {
			t.Errorf("%s: median = %d of %d; want 7000 of 1", name, ms, of)
		}
		if id, _ := h.MaxID(); id != 1 {
			t.Errorf("%s: MaxID = %d, want 1: an unfinished run isn't history", name, id)
		}
	}
	check("a new database")
	check("a good database") // it isn't seeded again: the seed would fail on a duplicate otherwise

	for _, name := range []string{"garbage", "truncated", "a damaged page"} {
		b, _ := os.ReadFile(path)
		var body []byte
		switch name {
		case "garbage":
			body = []byte("not a database at all, not even close")
		case "truncated":
			body = b[:len(b)/2]
		default:
			// The header and schema page are intact, so only the integrity check sees it.
			body = slices.Clone(b)
			for i := 4096; i < len(body); i++ {
				body[i] = 0xa5
			}
		}
		os.WriteFile(path, body, 0o644)
		check(name)
		aside, _ := filepath.Glob(path + ".corrupt-*")
		if len(aside) == 0 {
			t.Errorf("%s: the bad file wasn't moved aside", name)
		}
		for _, a := range aside {
			os.Remove(a)
		}
	}
}

func TestQueueRecordsFinishedRuns(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	q := f.queue(ctx, Options{})
	t.Cleanup(cancel)
	j := waitFor(t, q, f.enqueue(q, f.commit("feature", map[string]string{"code": "0"}), "feature").ID, Passed)
	if q.history == nil {
		t.Fatal("the queue has no history")
	}
	if ms, of, err := q.history.Median("panyam/fake", "build", j.ID+1); err != nil || ms != 1000 || of != 1 {
		t.Errorf("Median(build) = %d of %d, %v; want 1000 of 1", ms, of, err)
	}
	cancel()
	q.Wait()

	// With state.json gone, a new daemon still numbers runs after the history's.
	os.Remove(filepath.Join(f.root, "state.json"))
	ctx2, cancel2 := context.WithCancel(context.Background())
	q2 := f.queue(ctx2, Options{})
	t.Cleanup(cancel2)
	if next := f.enqueue(q2, f.commit("feature", map[string]string{"code": "0"}), "feature").ID; next != j.ID+1 {
		t.Errorf("the next run is #%d, want #%d", next, j.ID+1)
	}
}

func TestRunPageShowsStepMedians(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	q := f.queue(ctx, Options{})
	t.Cleanup(cancel)
	waitFor(t, q, f.enqueue(q, f.commit("a", map[string]string{"code": "0"}), "a").ID, Passed)
	j := waitFor(t, q, f.enqueue(q, f.commit("b", map[string]string{"code": "0"}), "b").ID, Passed)
	srv := httptest.NewServer(Handler(q))
	defer srv.Close()

	resp, err := http.Get(fmt.Sprintf("%s/runs/%d/steps", srv.URL, j.ID))
	if err != nil {
		t.Fatal(err)
	}
	var steps []Step
	json.NewDecoder(resp.Body).Decode(&steps)
	resp.Body.Close()
	if len(steps) != 1 || steps[0].MedianMS != 1000 || steps[0].MedianOf != 1 {
		t.Errorf("/steps = %+v, want build's median 1000ms of 1", steps)
	}
	resp, _ = http.Get(fmt.Sprintf("%s/runs/%d", srv.URL, j.ID))
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	for _, want := range []string{`<th>Median</th>`, `<td class="median">1s of 1</td>`, `title="median 1s of 1 runs"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("run page lacks %q", want)
		}
	}
}

func TestFmtMSMatchesTimelineJS(t *testing.T) {
	for ms, want := range map[int64]string{0: "0s", 499: "0s", 500: "1s", 1950: "2s", 59000: "59s", 59600: "1m0s", 3723000: "62m3s"} {
		if got := fmtMS(ms); got != want {
			t.Errorf("fmtMS(%d) = %q, want %q", ms, got, want)
		}
	}
}

func TestAZeroMedianIsSent(t *testing.T) {
	b, _ := json.Marshal(Step{Name: "workflows", MedianMS: 0, MedianOf: 30})
	if !strings.Contains(string(b), `"median_ms":0,"median_of":30`) {
		t.Errorf("a 0ms median of 30 runs marshals as %s", b)
	}
}

package devci

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestStartBackfillsLinks(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	q := f.queue(ctx, Options{})
	t.Cleanup(cancel)
	j := waitFor(t, q, f.enqueue(q, f.commit("a", map[string]string{"code": "0"}), "a").ID, Passed)
	waitLinked(t, q, j.ID)
	cancel()
	q.Wait()

	// A state.json from before runs were linked.
	b, _ := os.ReadFile(q.statePath())
	var jobs []Job
	if err := json.Unmarshal(b, &jobs); err != nil {
		t.Fatal(err)
	}
	for i := range jobs {
		jobs[i].PRs, jobs[i].Linked = nil, time.Time{}
	}
	b, _ = json.Marshal(jobs)
	os.WriteFile(q.statePath(), b, 0o644)

	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	q2 := f.queue(ctx2, Options{})
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, _ := q2.Job(j.ID)
		if !got.Linked.IsZero() && len(got.PRs) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %d wasn't backfilled: linked %v, prs %v", j.ID, got.Linked, got.PRs)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

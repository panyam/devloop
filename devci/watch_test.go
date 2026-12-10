package serve

import (
	"context"
	"os"
	"strings"
	"testing"
)

// pinned is a scripts/local-ci that records how it was called and exits with the commit's code.
const pinned = "#!/bin/sh\necho \"pinned $*\" >>\"$PINNED_LOG\"\nexit \"$(cat code)\"\n"

func TestMainJobRunsThePinnedScript(t *testing.T) {
	f := newFixture(t)
	log := t.TempDir() + "/pinned.log"
	t.Setenv("PINNED_LOG", log)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	sha := f.commit("main", map[string]string{"code": "0", "scripts/local-ci": pinned})

	j := q.add(Request{Dir: f.clone, Repo: "panyam/fake", SHA: sha, Branch: "main", Kind: KindMain})
	waitFor(t, q, j.ID, Passed)
	b, _ := os.ReadFile(log)
	if got := strings.TrimSpace(string(b)); got != "pinned local-ci --sha "+sha+" --branch main" {
		t.Errorf("pinned script saw %q", got)
	}

	bare := f.commit("other", map[string]string{"code": "0"})
	run(t, f.clone, "git", "rm", "-q", "scripts/local-ci")
	run(t, f.clone, "git", "commit", "-qm", "drop the pin")
	bare = run(t, f.clone, "git", "rev-parse", "HEAD")
	if got := waitFor(t, q, q.add(Request{Dir: f.clone, Repo: "panyam/fake", SHA: bare, Branch: "other", Kind: KindMain}).ID, Errored); !strings.Contains(got.Err, "has no scripts/local-ci") {
		t.Errorf("Err = %q", got.Err)
	}

	if _, err := q.Enqueue(Request{Dir: f.clone, Repo: "panyam/fake", SHA: sha, Runner: f.runner, Kind: KindMain}); err == nil {
		t.Error("a request started a main run")
	}
}

package dagbump

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mid's change for app sits on dev/app-main, and origin's main has moved
// past the branch point. DevLand merges main in, runs mid's checks, pushes
// the branch, and fast-forwards origin's main to it.
func TestDevLandMergesMainIntoADevBranchAndFastForwardsMain(t *testing.T) {
	t.Setenv("GOPROXY", "off")
	g, mid := devPinFixture(t, false, false)
	commitFile(t, mid, "other.go", "package mid\n")
	sh(t, mid, "git push -q origin main && git checkout -q -b dev/app-main HEAD~1")
	commitFile(t, mid, "change.go", "package mid\n\nfunc Change() {}\n")
	work := gitOut(t, mid, "rev-parse", "HEAD")

	out := &strings.Builder{}
	landed, err := g.DevLand(g.Project("app"), &Runner{Out: out}, DevPinOptions{})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if landed["mid"] != mid || landed["app"] == "" {
		t.Fatalf("landed = %v, want mid and app", landed)
	}
	main := gitOut(t, mid, "ls-remote", "origin", "refs/heads/main")
	head := gitOut(t, mid, "rev-parse", "HEAD")
	if !strings.HasPrefix(main, head) {
		t.Fatalf("origin's main = %s, want mid's merged HEAD %s", main, head)
	}
	if _, err := git(mid, "merge-base", "--is-ancestor", work, head); err != nil {
		t.Error("the merged HEAD lost mid's change")
	}
	if !strings.Contains(out.String(), "go test") {
		t.Errorf("no checks ran:\n%s", out)
	}
}

func TestDevLandRefusesUnpushedCommitsOnMain(t *testing.T) {
	g, _ := devPinFixture(t, false, true)
	_, err := g.DevLand(g.Project("app"), &Runner{Out: io.Discard}, DevPinOptions{})
	if err == nil || !strings.Contains(err.Error(), "commits on main that origin lacks") {
		t.Fatalf("err = %v", err)
	}
}

func TestDevLandStopsOnAConflictAndAbortsTheMerge(t *testing.T) {
	g, mid := devPinFixture(t, false, false)
	commitFile(t, mid, "x.go", "package mid\n\nconst X = 1\n")
	sh(t, mid, "git push -q origin main && git checkout -q -b dev/app-main HEAD~1")
	commitFile(t, mid, "x.go", "package mid\n\nconst X = 2\n")
	_, err := g.DevLand(g.Project("app"), &Runner{Out: io.Discard}, DevPinOptions{})
	if err == nil || !strings.Contains(err.Error(), "resolve it by hand") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(mid, ".git", "MERGE_HEAD")); err == nil {
		t.Error("the conflicted merge is still in progress")
	}
}

// After dev release ships mid's move, mid is no longer picked.
func TestResetDevHeadsClearsTheMovedState(t *testing.T) {
	g, _ := devPinFixture(t, false, true)
	app := g.Project("app").Dir
	s, err := ReadDevState(app)
	must(t, err)
	if picked, _ := s.Picked(DevPinOptions{}); !picked["mid"] {
		t.Fatal("mid moved, yet it isn't picked")
	}
	must(t, ResetDevHeads(app))
	s, err = ReadDevState(app)
	must(t, err)
	if picked, _ := s.Picked(DevPinOptions{}); picked["mid"] {
		t.Error("after ResetDevHeads, mid is still picked")
	}
}

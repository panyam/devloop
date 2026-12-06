package forgemirror

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSyncCreatesAndPushes(t *testing.T) {
	fx := newFixture(t)
	pub := fx.repo(t, "pub", false)
	run(t, pub.work, "tag", "v1")
	pub.push("v1")
	fx.repo(t, "priv", true)
	fx.repo(t, ".github", false)

	sum := fx.sync(t, Options{})
	if sum.Created != 2 || sum.Synced != 2 || len(sum.Failures) != 0 {
		t.Fatalf("summary %s, failures %v\n%s", sum, sum.Failures, fx.out)
	}
	sameRefs(t, "lab pub", refs(t, fx.lab.path("acme", "pub")), refs(t, pub.bare))
	sameRefs(t, "berg pub", refs(t, fx.berg.path("acme", "pub")), refs(t, pub.bare))
	if _, err := fx.berg.Get("acme", "priv"); err != ErrNotFound {
		t.Error("a private repo reached the public-only target")
	}
	if _, err := fx.lab.Get("acme", ".github"); err != ErrNotFound {
		t.Error("a repo named .* was mirrored")
	}
	for _, e := range []Entry{{"lab", "acme/pub"}, {"berg", "acme/pub"}, {"lab", "acme/priv"}} {
		if !fx.r.State.Has(e.Target, e.Repo) {
			t.Errorf("state lacks %v", e)
		}
	}
	if _, ok := fx.r.State.SyncedAt("lab", "acme/pub"); !ok {
		t.Error("no sync record for lab acme/pub")
	}
	if !strings.HasPrefix(fx.r.State.LastRun(), "") || !strings.Contains(fx.r.State.LastRun(), "synced 2, created 2") {
		t.Errorf("last-run = %q", fx.r.State.LastRun())
	}

	// A second run creates nothing and pushes the new commit.
	c := pub.commit("second")
	pub.push("main")
	sum = fx.sync(t, Options{})
	if sum.Created != 0 || len(sum.Failures) != 0 {
		t.Fatalf("second run: %s %v", sum, sum.Failures)
	}
	if got := refs(t, fx.lab.path("acme", "pub"))["refs/heads/main"]; got != c {
		t.Errorf("lab main = %s, want %s", got, c)
	}
}

func TestSyncCapsNewMirrors(t *testing.T) {
	fx := newFixture(t)
	one := 1
	fx.r.Config.MaxNew = &one
	fx.repo(t, "a", false)
	fx.repo(t, "b", false)
	sum := fx.sync(t, Options{})
	if sum.Created != 1 || sum.Deferred != 2 {
		t.Fatalf("summary %s, want created 1 and deferred 2 (one repo on two targets)", sum)
	}
	if n := fx.lab.called("create") + fx.berg.called("create"); n != 2 {
		t.Errorf("%d creates, want 2: one repo on both targets", n)
	}
}

func TestSyncPushesRefsInBatches(t *testing.T) {
	fx := newFixture(t)
	fx.r.Batch = 25
	u := fx.repo(t, "tags", false)
	for i := 0; i < 59; i++ {
		run(t, u.work, "tag", fmt.Sprintf("v0.0.%d", i))
	}
	run(t, u.work, "push", "-q", "origin", "--tags")
	if err := fx.lab.Create("acme", "tags", false, "", ""); err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(fx.lab.path("acme", "tags"), "hooks", "pre-receive")
	log := filepath.Join(fx.root, "pushes")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho push >> "+log+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if sum := fx.sync(t, Options{Only: "acme/tags"}); len(sum.Failures) != 0 {
		t.Fatalf("%v\n%s", sum.Failures, fx.out)
	}
	data, _ := os.ReadFile(log)
	if n := strings.Count(string(data), "push"); n != 3 {
		t.Errorf("60 refs went in %d pushes, want 3 of at most 25", n)
	}
	sameRefs(t, "lab tags", refs(t, fx.lab.path("acme", "tags")), refs(t, u.bare))
}

func TestSyncSkipsDivergedMirror(t *testing.T) {
	fx := newFixture(t)
	u := fx.repo(t, "app", false)
	fx.sync(t, Options{})

	// Someone pushes a commit straight to the lab mirror, then GitHub moves on.
	clone := filepath.Join(fx.root, "lab-clone")
	run(t, fx.root, "clone", "-q", "-b", "main", fx.lab.path("acme", "app"), clone)
	run(t, clone, "commit", "-q", "--allow-empty", "-m", "made on the mirror")
	run(t, clone, "push", "-q", "origin", "main")
	rogue := run(t, clone, "rev-parse", "HEAD")
	next := u.commit("on GitHub")
	u.push("main")

	sum := fx.sync(t, Options{})
	if len(sum.Diverged) != 1 || sum.Diverged[0] != "lab acme/app" {
		t.Fatalf("diverged = %v, want [lab acme/app]\n%s", sum.Diverged, fx.out)
	}
	if got := refs(t, fx.lab.path("acme", "app"))["refs/heads/main"]; got != rogue {
		t.Errorf("the sync replaced the mirror's own commit: main = %s", got)
	}
	if got := refs(t, fx.berg.path("acme", "app"))["refs/heads/main"]; got != next {
		t.Errorf("berg should still sync: main = %s, want %s", got, next)
	}
	if got := fx.r.State.Diverged("lab", "acme/app"); len(got) != 1 || got[0] != "ahead refs/heads/main" {
		t.Errorf("diverged record = %v", got)
	}
	if len(fx.notes) == 0 {
		t.Error("no notification for the diverged mirror")
	}

	sum = fx.sync(t, Options{Only: "acme/app", Overwrite: true})
	if len(sum.Diverged) != 0 || len(sum.Failures) != 0 {
		t.Fatalf("overwrite: %s %v", sum, sum.Failures)
	}
	if got := refs(t, fx.lab.path("acme", "app"))["refs/heads/main"]; got != next {
		t.Errorf("after overwrite main = %s, want %s", got, next)
	}
	if fx.r.State.Diverged("lab", "acme/app") != nil {
		t.Error("overwrite left the diverged record")
	}
	if fx.lab.called("unprotect") != 1 {
		t.Errorf("unprotect calls = %d, want 1 before the force push", fx.lab.called("unprotect"))
	}
}

func TestSyncFollowsGitHubRewrite(t *testing.T) {
	fx := newFixture(t)
	u := fx.repo(t, "app", false)
	base := run(t, u.work, "rev-parse", "HEAD")
	u.commit("dropped later")
	u.push("main")
	fx.sync(t, Options{})
	run(t, u.work, "reset", "-q", "--hard", base)
	c := u.commit("rewritten")
	u.push("main")

	sum := fx.sync(t, Options{})
	if len(sum.Diverged) != 0 || len(sum.Failures) != 0 {
		t.Fatalf("a rewrite on GitHub should sync: %s %v", sum, sum.Diverged)
	}
	if got := refs(t, fx.lab.path("acme", "app"))["refs/heads/main"]; got != c {
		t.Errorf("main = %s, want %s", got, c)
	}
}

func TestDeletions(t *testing.T) {
	fx := newFixture(t)
	fx.repo(t, "gone", false)
	fx.repo(t, "old", false)
	fx.repo(t, "closing", false)
	fx.repo(t, "keep", false)
	fx.sync(t, Options{})

	// gone is deleted on GitHub, old is renamed to new, closing turns private.
	fx.src.repos = []SourceRepo{{Owner: "acme", Name: "new"}, {Owner: "acme", Name: "closing", Private: true}, {Owner: "acme", Name: "keep"}}
	fx.src.renamed["acme/old"] = "acme/new"
	newUpstream(t, fx.root, "acme", "new").commit("x")
	run(t, filepath.Join(fx.root, "work", "acme", "new"), "push", "-q", "origin", "main")

	fx.r.Config.MaxDelete = 2
	sum := fx.sync(t, Options{})
	if sum.Deleted != 0 {
		t.Fatalf("over the cap, deleted %d", sum.Deleted)
	}
	if !strings.Contains(fx.out.String(), "more than 2; deleted none") {
		t.Errorf("no cap message:\n%s", fx.out)
	}

	fx.r.Config.MaxDelete = 5
	fx.out.Reset()
	sum = fx.sync(t, Options{})
	want := []string{"lab acme/gone", "berg acme/gone", "lab acme/old", "berg acme/old", "berg acme/closing"}
	if sum.Deleted != len(want) {
		t.Fatalf("deleted %d, want %d\n%s", sum.Deleted, len(want), fx.out)
	}
	for _, w := range want {
		target, repo, _ := strings.Cut(w, " ")
		if fx.r.State.Has(target, repo) {
			t.Errorf("state still has %s", w)
		}
	}
	for _, keep := range []string{"lab acme/keep", "berg acme/keep", "lab acme/closing", "lab acme/new"} {
		target, repo, _ := strings.Cut(keep, " ")
		if !fx.r.State.Has(target, repo) {
			t.Errorf("state lost %s", keep)
		}
	}
	if _, err := fx.lab.Get("acme", "closing"); err != nil {
		t.Errorf("lab acme/closing should stay, now private: %v", err)
	}
	if fx.lab.called("visibility acme/closing true") != 1 {
		t.Error("lab acme/closing was not made private")
	}
}

func TestDeletionsOnlyTouchStateEntries(t *testing.T) {
	fx := newFixture(t)
	fx.repo(t, "app", false)
	// A repo made by hand on the forge, unknown to GitHub and to the state file.
	if err := fx.lab.Create("acme", "handmade", false, "", ""); err != nil {
		t.Fatal(err)
	}
	fx.sync(t, Options{})
	if fx.lab.called("delete") != 0 {
		t.Error("deleted a mirror the state file does not list")
	}
}

func TestOnlySkipsDeletions(t *testing.T) {
	fx := newFixture(t)
	fx.repo(t, "a", false)
	fx.repo(t, "b", false)
	fx.sync(t, Options{})
	fx.src.repos = fx.src.repos[:1]
	fx.sync(t, Options{Only: "acme/a"})
	if fx.lab.called("delete") != 0 {
		t.Error("--only ran the deletion pass")
	}
}

func TestDryRunChangesNothing(t *testing.T) {
	fx := newFixture(t)
	fx.repo(t, "app", false)
	sum := fx.sync(t, Options{DryRun: true})
	if fx.lab.called("create")+fx.berg.called("create") != 0 {
		t.Error("a dry run created a mirror")
	}
	if sum.Created != 1 || !strings.Contains(fx.out.String(), "would create lab acme/app") ||
		!strings.Contains(fx.out.String(), "would push acme/app to lab, berg") {
		t.Errorf("dry run output:\n%s", fx.out)
	}
	if fx.r.State.LastRun() != "" || len(fx.r.State.Entries()) != 0 {
		t.Error("a dry run wrote state")
	}
}

func TestStatus(t *testing.T) {
	fx := newFixture(t)
	u := fx.repo(t, "app", false)
	fx.repo(t, "priv", true)
	one := 1
	fx.r.Config.MaxNew = &one
	fx.r.Config.Jobs = 1 // so app, listed first, takes the one creation slot
	fx.sync(t, Options{})
	u.commit("ahead of the mirrors")
	u.push("main")

	fx.out.Reset()
	if err := fx.r.Status("acme/app"); err != nil {
		t.Fatal(err)
	}
	out := fx.out.String()
	for _, want := range []string{"last run: ", "lab:      1 of 1 mirrored", "acme/app (public):",
		"lab: last synced ", "differs from GitHub", "behind refs/heads/main 1 commits"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}

	fx.out.Reset()
	if err := fx.r.Status(""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fx.out.String(), "lab:      1 of 2 mirrored, 1 waiting to be created") {
		t.Errorf("summary:\n%s", fx.out)
	}
}

// A new mirror takes the first branch pushed as its default. Sorted, a
// dependabot branch goes before main, so the sync has to set main.
func TestSyncSetsDefaultBranch(t *testing.T) {
	fx := newFixture(t)
	u := fx.repo(t, "pub", false)
	run(t, u.work, "branch", "dependabot/bump")
	u.push("dependabot/bump")

	if sum := fx.sync(t, Options{}); len(sum.Failures) != 0 {
		t.Fatalf("summary %s, failures %v\n%s", sum, sum.Failures, fx.out)
	}
	for name, f := range map[string]*fakeForge{"lab": fx.lab, "berg": fx.berg} {
		if got := f.defaultBranch(t, "acme", "pub"); got != "main" {
			t.Errorf("%s default branch = %q, want main", name, got)
		}
	}
	before := fx.lab.called("default ")
	fx.sync(t, Options{})
	if n := fx.lab.called("default "); n != before {
		t.Errorf("a run with the right default set it again (%d calls, was %d)", n, before)
	}
}

// A mirror whose default is a branch GitHub then deletes: the forge refuses
// to delete its default, so the sync moves the default to main first.
func TestSyncDeletesOldDefaultBranch(t *testing.T) {
	fx := newFixture(t)
	u := fx.repo(t, "pub", false)
	run(t, u.work, "branch", "dependabot/bump")
	u.push("dependabot/bump")
	fx.sync(t, Options{})
	if err := fx.lab.SetDefaultBranch("acme", "pub", "dependabot/bump"); err != nil {
		t.Fatal(err)
	}

	u.push(":dependabot/bump")
	if sum := fx.sync(t, Options{}); len(sum.Failures) != 0 {
		t.Fatalf("summary %s, failures %v\n%s", sum, sum.Failures, fx.out)
	}
	sameRefs(t, "lab pub", refs(t, fx.lab.path("acme", "pub")), refs(t, u.bare))
	if got := fx.lab.defaultBranch(t, "acme", "pub"); got != "main" {
		t.Errorf("lab default branch = %q, want main", got)
	}
}

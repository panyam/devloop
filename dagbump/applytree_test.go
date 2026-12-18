package dagbump

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// base's clone looks like agni's on 2026-12-18: a go.work from dev on, an
// uncommitted edit, and a pre-push hook that refuses a push from a folder
// with a go.work, as dagbump dev check does. apply releases base from a
// clean worktree and leaves the clone as it was.
func TestApplyReleasesFromACleanTreeAndLeavesTheCloneAlone(t *testing.T) {
	m, root, base, _ := applyFixture(t)
	pf, path := writePlan(t, m, "base")
	for _, pu := range pf.Units {
		pu.Bump, pu.Notes = "patch", "notes\n"
		if pu.Unit != "base" {
			pu.Skip = true
		}
	}
	must(t, pf.Save(path))
	must(t, os.WriteFile(filepath.Join(base, "go.work"), []byte("go 1.22\n\nuse .\nuse ../nowhere\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(base, "base.go"), []byte("package base\n\n// mid-edit\n"), 0o644))
	hook := filepath.Join(base, ".git", "hooks", "pre-push")
	must(t, os.WriteFile(hook, []byte("#!/bin/sh\n[ -f go.work ] && { echo 'dev check: refused' >&2; exit 1; }\nexit 0\n"), 0o755))
	head := gitOut(t, base, "rev-parse", "HEAD")

	out := &strings.Builder{}
	if err := Apply(m, pf, ApplyOptions{Out: out}); err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	remote := filepath.Join(root, "remotes", "base.git")
	if _, err := git(remote, "rev-parse", "-q", "--verify", "refs/tags/v0.1.1"); err != nil {
		t.Fatalf("origin has no v0.1.1:\n%s", out)
	}
	if got, _ := os.ReadFile(filepath.Join(base, "base.go")); string(got) != "package base\n\n// mid-edit\n" {
		t.Errorf("the clone's uncommitted edit changed to %q", got)
	}
	if _, err := os.Stat(filepath.Join(base, "go.work")); err != nil {
		t.Error("the clone's go.work is gone")
	}
	if got := gitOut(t, base, "rev-parse", "HEAD"); got != head {
		t.Errorf("the dirty clone moved from %s to %s", head, got)
	}
	if isDir(applyTreeDir(base, "base")) {
		t.Error("apply left its worktree after a release that succeeded")
	}
	if !strings.Contains(out.String(), "has uncommitted changes, so it stays behind") {
		t.Errorf("no note that the clone stays behind:\n%s", out)
	}
}

// The plan saw a commit only the clone has. apply releases what origin has,
// so it refuses, and says to push first.
func TestApplyRefusesAPlanHeadOriginLacks(t *testing.T) {
	m, _, base, _ := applyFixture(t)
	commitFile(t, base, "local.go", "package base\n")
	pf, _ := writePlan(t, m, "base")
	for _, pu := range pf.Units {
		pu.Bump, pu.Notes = "patch", "notes\n"
	}
	err := Apply(m, pf, ApplyOptions{Out: &strings.Builder{}})
	if err == nil || !strings.Contains(err.Error(), "origin/main doesn't have it") || !strings.Contains(err.Error(), "push") {
		t.Fatalf("err = %v, want a refusal that says to push", err)
	}
}

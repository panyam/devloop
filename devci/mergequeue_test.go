package devci

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestQueuedPRsKeepsTheLabelledOnesInNumberOrder(t *testing.T) {
	dir := t.TempDir()
	pulls := `[
 {"number": 12, "title": "late", "html_url": "u12", "labels": [{"name": "queue"}], "head": {"sha": "c12", "ref": "b12"}},
 {"number": 10, "title": "unlabelled", "html_url": "u10", "labels": [{"name": "bug"}], "head": {"sha": "c10", "ref": "b10"}},
 {"number": 11, "title": "early", "html_url": "u11", "labels": [{"name": "bug"}, {"name": "queue"}], "head": {"sha": "c11", "ref": "b11"}}
]`
	os.WriteFile(filepath.Join(dir, "pulls.json"), []byte(pulls), 0o644)
	script := "#!/bin/sh\necho \"$*\" >> " + filepath.Join(dir, "calls") + "\ncat " + filepath.Join(dir, "pulls.json") + "\n"
	os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_TOKEN", "")

	got, err := GH{}.QueuedPRs("panyam/fake", "queue")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Number != 11 || got[1].Number != 12 || got[0].Head != "c11" || got[0].Branch != "b11" || got[0].State != "open" {
		t.Errorf("QueuedPRs = %+v, want #11 then #12", got)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "calls")); len(b) == 0 || !strings.Contains(string(b), "repos/panyam/fake/pulls?state=open") {
		t.Errorf("calls: %s", b)
	}
}

// prRepo makes a bare origin with a main commit and one refs/pull/<n>/head per entry of prs,
// each changing one file from main, and returns origin, main's commit and the PRs.
func prRepo(t *testing.T, prs map[int][2]string) (string, string, []PRInfo) {
	t.Helper()
	base := t.TempDir()
	origin := filepath.Join(base, "origin.git")
	run(t, base, "git", "init", "-q", "--bare", "-b", "main", origin)
	work := filepath.Join(base, "work")
	run(t, base, "git", "clone", "-q", origin, work)
	run(t, work, "git", "config", "user.email", "t@example.com")
	run(t, work, "git", "config", "user.name", "t")
	os.WriteFile(filepath.Join(work, "a.txt"), []byte("a\n"), 0o644)
	run(t, work, "git", "add", "-A")
	run(t, work, "git", "commit", "-q", "-m", "main")
	run(t, work, "git", "push", "-q", "origin", "main")
	main := run(t, work, "git", "rev-parse", "HEAD")
	var out []PRInfo
	for n := 1; n <= len(prs); n++ {
		file, body := prs[n][0], prs[n][1]
		run(t, work, "git", "checkout", "-q", "--detach", main)
		os.WriteFile(filepath.Join(work, file), []byte(body), 0o644)
		run(t, work, "git", "add", "-A")
		run(t, work, "git", "commit", "-q", "-m", fmt.Sprintf("pr %d", n))
		head := run(t, work, "git", "rev-parse", "HEAD")
		run(t, work, "git", "push", "-q", "origin", fmt.Sprintf("HEAD:refs/pull/%d/head", n))
		out = append(out, PRInfo{Number: n, Title: fmt.Sprintf("change %d", n), Head: head, Branch: fmt.Sprintf("b%d", n)})
	}
	return origin, main, out
}

func TestBuildBatchMergesInOrderAndDropsAConflict(t *testing.T) {
	// No global identity, as on CI.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	origin, main, prs := prRepo(t, map[int][2]string{1: {"a.txt", "one\n"}, 2: {"b.txt", "two\n"}, 3: {"a.txt", "three\n"}})
	clone := filepath.Join(t.TempDir(), "clone")
	run(t, filepath.Dir(clone), "git", "clone", "-q", origin, clone)
	wt := filepath.Join(t.TempDir(), "batch")

	b, err := buildBatch(clone, wt, main, prs)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.PRs) != 2 || b.PRs[0].Number != 1 || b.PRs[1].Number != 2 || len(b.Dropped) != 1 || b.Dropped[0].Number != 3 {
		t.Fatalf("merged %+v, dropped %+v; want #1 and #2 merged, #3 dropped", b.PRs, b.Dropped)
	}
	if got := run(t, clone, "git", "rev-parse", b.SHA+"^1^1"); got != main {
		t.Errorf("the batch's first parents should lead back to main %s, got %s", short(main), short(got))
	}
	if got := run(t, clone, "git", "log", "--format=%s", "--first-parent", main+".."+b.SHA); got != "Merge pull request #2 from b2\nMerge pull request #1 from b1" {
		t.Errorf("merge subjects:\n%s", got)
	}
	if a, bb := run(t, clone, "git", "show", b.SHA+":a.txt"), run(t, clone, "git", "show", b.SHA+":b.txt"); a != "one" || bb != "two" {
		t.Errorf("a.txt %q, b.txt %q", a, bb)
	}
	if got := run(t, clone, "git", "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 1 {
		t.Errorf("the batch's worktree is still registered:\n%s", got)
	}
}

func TestBuildBatchWithEveryPRDroppedIsTheBase(t *testing.T) {
	origin, main, prs := prRepo(t, map[int][2]string{1: {"a.txt", "one\n"}, 2: {"a.txt", "two\n"}})
	clone := filepath.Join(t.TempDir(), "clone")
	run(t, filepath.Dir(clone), "git", "clone", "-q", origin, clone)

	b, err := buildBatch(clone, filepath.Join(t.TempDir(), "batch"), main, prs[1:])
	if err != nil || b.SHA == main || len(b.PRs) != 1 {
		t.Fatalf("one clean PR: %+v %v", b, err)
	}
	// #1 and #2 both change a.txt, so on top of #2 alone nothing else fits: the base itself.
	b, err = buildBatch(clone, filepath.Join(t.TempDir(), "batch"), b.SHA, prs[:1])
	if err != nil || len(b.PRs) != 0 || len(b.Dropped) != 1 || b.SHA != b.Base {
		t.Errorf("every PR dropped: %+v %v", b, err)
	}
}

// ghAnswering puts a gh on PATH that prints answer, or prints it to stderr and fails when fail
// is set, and logs its arguments. It returns the log.
func ghAnswering(t *testing.T, answer string, fail bool) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\n"
	if fail {
		script += "echo '" + answer + "'\necho 'gh: Not Found (HTTP 404)' >&2\nexit 1\n"
	} else {
		script += "echo '" + answer + "'\n"
	}
	os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_TOKEN", "")
	return log
}

func TestRequiredChecks(t *testing.T) {
	ghAnswering(t, `{"contexts": ["ci/local", "scan"], "checks": [{"context": "scan"}, {"context": "browser-test (1/5)"}]}`, false)
	got, err := GH{}.RequiredChecks("panyam/fake", "main")
	if err != nil || strings.Join(got, ",") != "ci/local,scan,browser-test (1/5)" {
		t.Errorf("RequiredChecks = %q, %v", got, err)
	}

	ghAnswering(t, `{"message": "Branch not protected"}`, true)
	if got, err := (GH{}).RequiredChecks("panyam/fake", "main"); err != nil || got != nil {
		t.Errorf("an unprotected branch: %q, %v", got, err)
	}
}

func TestRemoveLabelIgnoresAMissingLabel(t *testing.T) {
	log := ghAnswering(t, `{"message": "Label does not exist"}`, true)
	if err := (GH{}).RemoveLabel("panyam/fake", 12, "queue"); err != nil {
		t.Errorf("RemoveLabel on a PR without the label: %v", err)
	}
	if b, _ := os.ReadFile(log); !strings.Contains(string(b), "-X DELETE repos/panyam/fake/issues/12/labels/queue") {
		t.Errorf("calls: %s", b)
	}
}

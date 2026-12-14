package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const config = `
go_modules: ["."]
everything: [go.mod]
ignore: [README.md]
groups:
  scan:
    always: true
  go:
    go: ["./..."]
  web:
    paths: ["web/**"]
`

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// repo makes a git repo with a Go module, the config and one commit, and changes into it.
func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":             "module example.com/r\n\ngo 1.22\n",
		"lib/lib.go":         "package lib\n\nconst X = 1\n",
		"app/app.go":         "package app\n\nimport \"example.com/r/lib\"\n\nconst Y = lib.X\n",
		"web/a.ts":           "x\n",
		"README.md":          "r\n",
		"ci/affected.yaml":   config,
		"ci/replay_ok.json":  `[{"pr": 1, "run": 10, "files": ["lib/lib.go"], "failed": ["go"]}]`,
		"ci/replay_bad.json": `[{"pr": 2, "run": 20, "files": ["web/a.ts"], "failed": ["go"]}]`,
	}
	for name, body := range files {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "add", "-A")
	git(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "base")
	t.Chdir(dir)
	return dir
}

func runCLI(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(args, strings.NewReader(stdin), &out, &errb)
	return code, out.String(), errb.String()
}

func TestCLISelectsFromTheDiff(t *testing.T) {
	dir := repo(t)
	git(t, dir, "checkout", "-q", "-b", "pr")
	os.WriteFile(filepath.Join(dir, "lib/lib.go"), []byte("package lib\n\nconst X = 2\n"), 0o644)
	git(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qam", "change lib")
	outputs := filepath.Join(t.TempDir(), "out")

	code, out, errs := runCLI(t, "", "--base", "main", "--github-output", outputs)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	for _, want := range []string{"go       true   ./app matches ./...", "web      false", "go_pkgs  ./app ./lib", "./app: ./app imports ./lib"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	b, _ := os.ReadFile(outputs)
	if got := string(b); got != "all=false\nscan=true\ngo=true\nweb=false\ngo_pkgs=./app ./lib\n" {
		t.Errorf("github outputs:\n%s", got)
	}
}

func TestCLIStdinAllAndFallbacks(t *testing.T) {
	repo(t)
	if _, out, _ := runCLI(t, "web/a.ts\nREADME.md\n", "--files", "-"); !strings.Contains(out, "web      true") || !strings.Contains(out, "go       false") {
		t.Errorf("web only:\n%s", out)
	}
	if _, out, _ := runCLI(t, "", "--all"); !strings.Contains(out, "everything: --all") || !strings.Contains(out, "go_pkgs  ./...") {
		t.Errorf("--all:\n%s", out)
	}
	// A base git doesn't know selects everything rather than nothing.
	if code, out, _ := runCLI(t, "", "--base", "no-such-ref"); code != 0 || !strings.Contains(out, "everything: couldn't list the changed files") {
		t.Errorf("bad base, exit %d:\n%s", code, out)
	}
}

func TestCLIRefusesABrokenConfig(t *testing.T) {
	dir := repo(t)
	os.WriteFile(filepath.Join(dir, "ci/affected.yaml"), []byte("groups: [\n"), 0o644)
	if code, _, errs := runCLI(t, "", "--all"); code != 2 || !strings.Contains(errs, "ci/affected.yaml") {
		t.Errorf("exit %d, stderr %q", code, errs)
	}
}

func TestReplay(t *testing.T) {
	repo(t)
	if code, out, errs := runCLI(t, "", "replay", "--fixture", "ci/replay_ok.json"); code != 0 || !strings.Contains(out, "1 runs, 1 narrowed below everything, 0 missed") {
		t.Errorf("ok fixture, exit %d: %s%s", code, out, errs)
	}
	if code, out, _ := runCLI(t, "", "replay", "--fixture", "ci/replay_bad.json"); code != 1 || !strings.Contains(out, "MISS #2 (run 20): go failed") {
		t.Errorf("bad fixture, exit %d: %s", code, out)
	}
}

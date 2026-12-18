package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDevGoWorkEnvFindsTheRepoFile(t *testing.T) {
	repo := t.TempDir()
	sub := filepath.Join(repo, "services", "api")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOWORK", "")
	os.Unsetenv("GOWORK")
	if got := devGoWorkEnv(sub); got != nil {
		t.Fatalf("no dev.go.work yet, got %v", got)
	}
	work := filepath.Join(repo, "dev.go.work")
	if err := os.WriteFile(work, []byte("go 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := devGoWorkEnv(sub); len(got) != 1 || got[0] != "GOWORK="+work {
		t.Fatalf("got %v, want GOWORK=%s", got, work)
	}
	t.Setenv("GOWORK", "off")
	if got := devGoWorkEnv(sub); got != nil {
		t.Fatalf("GOWORK is set, yet got %v", got)
	}
}

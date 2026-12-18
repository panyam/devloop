package dagbump

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func readHook(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, ".git", "hooks", "pre-push"))
	must(t, err)
	return string(data)
}

func writeHook(t *testing.T, dir, body string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Join(dir, ".git", "hooks"), 0o755))
	must(t, os.WriteFile(filepath.Join(dir, ".git", "hooks", "pre-push"), []byte(body), 0o755))
}

func TestInstallDevGuardWritesAHook(t *testing.T) {
	dir := repo(t, t.TempDir(), "app", map[string]string{"a.txt": "a"})
	note, err := InstallDevGuard(dir, &Runner{Out: os.Stderr})
	must(t, err)
	if !strings.Contains(note, "wrote") || !strings.HasPrefix(readHook(t, dir), "#!/bin/sh\n"+DevGuardMarker) {
		t.Fatalf("note = %q, hook:\n%s", note, readHook(t, dir))
	}
	fi, err := os.Stat(filepath.Join(dir, ".git", "hooks", "pre-push"))
	must(t, err)
	if fi.Mode()&0o111 == 0 {
		t.Errorf("hook mode = %v, want executable", fi.Mode())
	}
	if note, err := InstallDevGuard(dir, &Runner{Out: os.Stderr}); err != nil || note != "" {
		t.Errorf("the hook already runs the guard, yet the second call = %q, %v", note, err)
	}
}

func TestInstallDevGuardUsesLocalCIsHook(t *testing.T) {
	dir := repo(t, t.TempDir(), "app", map[string]string{
		"scripts/local-ci": "#!/usr/bin/env bash\nprintf '#!/usr/bin/env bash\\n# local-ci shim\\nexit 0\\n' > .git/hooks/pre-push\n",
	})
	sh(t, dir, "chmod +x scripts/local-ci")
	_, err := InstallDevGuard(dir, &Runner{Out: os.Stderr})
	must(t, err)
	want := "#!/usr/bin/env bash\n" + DevGuardBlock + "# local-ci shim\nexit 0\n"
	if got := readHook(t, dir); got != want {
		t.Fatalf("hook:\n%s\nwant:\n%s", got, want)
	}
}

func TestInstallDevGuardAddsTheBlockToAShellHook(t *testing.T) {
	dir := repo(t, t.TempDir(), "app", map[string]string{"a.txt": "a"})
	writeHook(t, dir, "#!/bin/bash\necho mine\n")
	_, err := InstallDevGuard(dir, &Runner{Out: os.Stderr})
	must(t, err)
	if got, want := readHook(t, dir), "#!/bin/bash\n"+DevGuardBlock+"echo mine\n"; got != want {
		t.Fatalf("hook:\n%s\nwant:\n%s", got, want)
	}
}

func TestInstallDevGuardRefusesAHookItCantEdit(t *testing.T) {
	dir := repo(t, t.TempDir(), "app", map[string]string{"a.txt": "a"})
	writeHook(t, dir, "#!/usr/bin/env node\nconsole.log(1)\n")
	_, err := InstallDevGuard(dir, &Runner{Out: os.Stderr})
	if err == nil || !strings.Contains(err.Error(), "isn't a shell script") || !strings.Contains(err.Error(), DevGuardMarker) {
		t.Fatalf("err = %v", err)
	}

	tracked := repo(t, t.TempDir(), "app", map[string]string{".githooks/pre-push": "#!/bin/sh\nexit 0\n"})
	sh(t, tracked, "git config core.hooksPath .githooks")
	_, err = InstallDevGuard(tracked, &Runner{Out: os.Stderr})
	if err == nil || !strings.Contains(err.Error(), "is tracked") {
		t.Fatalf("err = %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(tracked, ".githooks", "pre-push"))
	if string(data) != "#!/bin/sh\nexit 0\n" {
		t.Errorf("the tracked hook changed:\n%s", data)
	}
}

// The block calls dagbump dev check only in dev mode, stops the push when
// the check fails, and clears GIT_DIR, which git sets for hooks.
func TestDevGuardBlockStopsAPushOnlyInDevMode(t *testing.T) {
	g, _ := devPinFixture(t, false, false)
	app := g.Project("app").Dir
	bin := t.TempDir()
	calls := filepath.Join(bin, "calls")
	must(t, os.WriteFile(filepath.Join(bin, "dagbump"), []byte("#!/bin/sh\necho \"$* GIT_DIR=$GIT_DIR\" >> "+calls+"\nexit 1\n"), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err := InstallDevGuard(app, &Runner{Out: os.Stderr})
	must(t, err)

	commitFile(t, app, "x.txt", "feat: one")
	if err := runSh(app, "git push -q origin main"); err == nil {
		t.Fatal("app is in dev mode and the check failed, yet the push went through")
	}
	got, _ := os.ReadFile(calls)
	if strings.TrimSpace(string(got)) != "dev check GIT_DIR=" {
		t.Fatalf("calls = %q", got)
	}

	_, err = DevOff(app, &Runner{Out: os.Stderr})
	must(t, err)
	must(t, os.Remove(calls))
	sh(t, app, "git push -q origin main")
	if _, err := os.Stat(calls); err == nil {
		t.Error("app is not in dev mode, yet the hook ran dagbump")
	}
}

func runSh(dir, script string) error {
	cmd := exec.Command("sh", "-c", script)
	cmd.Dir = dir
	return cmd.Run()
}

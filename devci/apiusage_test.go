package devci

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeGHCLI puts a gh on PATH that logs "<GH_TOKEN>|<args>" and answers []. With the deny file
// present it refuses the App's token with a 403, as GitHub does when the App lacks a permission.
func fakeGHCLI(t *testing.T) (log, deny string) {
	t.Helper()
	dir := t.TempDir()
	log, deny = filepath.Join(dir, "calls"), filepath.Join(dir, "deny")
	script := "#!/bin/sh\necho \"$GH_TOKEN|$*\" >> " + log + "\n" +
		"if [ \"$GH_TOKEN\" = inst-token ] && [ -f " + deny + " ]; then echo 'gh: Resource not accessible by integration (HTTP 403)' >&2; exit 1; fi\n" +
		"echo '[]'\n"
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_TOKEN", "")
	return log, deny
}

func calls(t *testing.T, log string) []string {
	t.Helper()
	b, _ := os.ReadFile(log)
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestReadsUseTheAppsToken(t *testing.T) {
	app, api := testApp(t)
	log, deny := fakeGHCLI(t)
	g := GH{App: app}
	_, before := apiUsage.Snapshot()

	if _, err := g.Releases("panyam/fake"); err != nil {
		t.Fatal(err)
	}
	if err := g.Status("panyam/fake", "abc", Context, "success", "ok"); err != nil {
		t.Fatal(err)
	}
	got := calls(t, log)
	if len(got) != 2 || !strings.HasPrefix(got[0], "inst-token|api repos/panyam/fake/releases") || !strings.HasPrefix(got[1], "|api -X POST repos/panyam/fake/statuses/abc") {
		t.Fatalf("a read should use the App's token and a write gh's login; calls:\n%s", strings.Join(got, "\n"))
	}

	// A repo without the App reads with gh's login, and GitHub isn't asked again for a while.
	g.Releases("panyam/other")
	g.Releases("panyam/other")
	lookups := 0
	for _, r := range api.requests {
		if strings.HasPrefix(r, "GET /repos/panyam/other/installation") {
			lookups++
		}
	}
	if got := calls(t, log); lookups != 1 || !strings.HasPrefix(got[3], "|api repos/panyam/other/releases") {
		t.Errorf("installation lookups for panyam/other = %d, want 1; calls:\n%s", lookups, strings.Join(got, "\n"))
	}

	// The App lacks a permission: the read retries with gh's login.
	os.WriteFile(deny, nil, 0o644)
	if _, err := g.PRs("panyam/fake"); err != nil {
		t.Fatalf("PRs after a 403 from the App: %v", err)
	}
	got = calls(t, log)
	if last := got[len(got)-2:]; !strings.HasPrefix(last[0], "inst-token|api repos/panyam/fake/pulls") || !strings.HasPrefix(last[1], "|api repos/panyam/fake/pulls") {
		t.Errorf("after a 403, calls end:\n%s", strings.Join(last, "\n"))
	}

	_, after := apiUsage.Snapshot()
	for k, want := range map[string]int{"Releases app": 1, "Releases user": 2, "Status user": 1, "PRs app": 1, "PRs user": 1} {
		if d := after[k] - before[k]; d != want {
			t.Errorf("%s counted %d, want %d", k, d, want)
		}
	}
}

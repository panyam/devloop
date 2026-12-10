package devci

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeLaunchd keeps which labels are loaded. A bootout drops its label only on the next print,
// the way launchd lets go a little after bootout returns.
type fakeLaunchd struct {
	loaded  map[string]bool
	leaving map[string]bool
	calls   []string
}

func (f *fakeLaunchd) run(args ...string) error {
	f.calls = append(f.calls, strings.Join(args, " "))
	switch args[0] {
	case "print":
		if f.leaving[args[1]] {
			delete(f.leaving, args[1])
			return nil
		}
		if !f.loaded[args[1]] {
			return errors.New("not loaded")
		}
	case "bootout":
		delete(f.loaded, args[1])
		f.leaving[args[1]] = true
	case "bootstrap":
		f.loaded["gui/501/"+Label] = true
	}
	return nil
}

func TestAgentInstallReplacesLocalCIServe(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "go-bin", "devci")
	os.MkdirAll(filepath.Dir(exe), 0o755)
	os.WriteFile(exe, []byte("binary"), 0o755)
	agents := filepath.Join(dir, "LaunchAgents")
	os.MkdirAll(agents, 0o755)
	os.WriteFile(filepath.Join(agents, OldLabel+".plist"), []byte("old"), 0o644)
	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer health.Close()

	l := &fakeLaunchd{loaded: map[string]bool{"gui/501/" + OldLabel: true}, leaving: map[string]bool{}}
	var out strings.Builder
	a := &Agent{
		Exe: exe, Bin: filepath.Join(dir, "root", "bin", "devci"), Root: filepath.Join(dir, "root"),
		RunnerRoot: "/cache/ci-actions", Manifest: "/dot/dagbump.yml", Agents: agents, Path: "/usr/bin:/a&b", Domain: "gui/501",
		URL: health.URL, Out: &out, Launchctl: l.run, Wait: time.Millisecond,
	}
	if err := a.Install(); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"print gui/501/" + OldLabel, "bootout gui/501/" + OldLabel, "print gui/501/" + OldLabel, "print gui/501/" + OldLabel,
		"print gui/501/" + Label,
		"bootstrap gui/501 " + filepath.Join(agents, Label+".plist"),
	}
	if got := strings.Join(l.calls, "\n"); got != strings.Join(want, "\n") {
		t.Errorf("launchctl calls:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}
	if b, _ := os.ReadFile(a.Bin); string(b) != "binary" {
		t.Errorf("bin = %q", b)
	}
	if _, err := os.Stat(filepath.Join(agents, OldLabel+".plist")); !os.IsNotExist(err) {
		t.Error("local-ci-serve's plist is still there")
	}
	plist, _ := os.ReadFile(filepath.Join(agents, Label+".plist"))
	for _, s := range []string{"<string>" + a.Bin + "</string>\n    <string>serve</string>", "<string>/usr/bin:/a&amp;b</string>", "<string>/cache/ci-actions</string>", "<string>-manifest</string><string>/dot/dagbump.yml</string>"} {
		if !strings.Contains(string(plist), s) {
			t.Errorf("plist lacks %q:\n%s", s, plist)
		}
	}
	if !strings.Contains(out.String(), "running at "+health.URL) {
		t.Errorf("out = %q", out.String())
	}

	if err := a.Stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(agents, Label+".plist")); !os.IsNotExist(err) {
		t.Error("Stop left the plist")
	}
	if l.loaded["gui/501/"+Label] {
		t.Error("Stop left the agent loaded")
	}
}

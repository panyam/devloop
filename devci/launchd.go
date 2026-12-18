package devci

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Label is the launchd label devci's login item runs under.
const Label = "com.github.panyam.devci"

// OldLabel is the label ci-actions's serve.sh installed local-ci-serve under. Install removes
// that agent, since both would listen on the same port.
const OldLabel = "com.github.panyam.local-ci-serve"

// Agent installs devci as a macOS login item.
type Agent struct {
	Exe        string // the running binary, copied to Bin
	Bin        string // where the login item runs devci from
	Root       string // devci's -root
	RunnerRoot string // devci's -runner-root
	Agents     string // the LaunchAgents folder
	Path       string // PATH for runs, so they find the same go, node, gh and make
	Manifest   string // dagbump's manifest for /tree, as install found it; empty for devci's default
	Workers    int    // devci's -workers; 0 keeps the installed plist's value, or devci's default
	PerRepo    int    // devci's -per-repo; 0 keeps the installed plist's value, or devci's default
	Domain     string // the launchctl domain, gui/<uid>
	URL        string // where Install checks /health
	Out        io.Writer
	// Launchctl runs launchctl with args and reports whether it succeeded.
	Launchctl func(args ...string) error
	// Wait is how long to sleep between checks. Zero means 500ms.
	Wait time.Duration
}

func (a *Agent) plistPath(label string) string { return filepath.Join(a.Agents, label+".plist") }

// Plist is the launch agent's property list. It runs Bin serve, keeps it alive, and logs to
// Root/daemon.log.
func (a *Agent) Plist() string {
	esc := func(s string) string {
		var b bytes.Buffer
		xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	logf := esc(filepath.Join(a.Root, "daemon.log"))
	manifest := ""
	if a.Manifest != "" {
		manifest = "\n    <string>-manifest</string><string>" + esc(a.Manifest) + "</string>"
	}
	if a.Workers > 0 {
		manifest += fmt.Sprintf("\n    <string>-workers</string><string>%d</string>", a.Workers)
	}
	if a.PerRepo > 0 {
		manifest += fmt.Sprintf("\n    <string>-per-repo</string><string>%d</string>", a.PerRepo)
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>` + Label + `</string>
  <key>ProgramArguments</key><array>
    <string>` + esc(a.Bin) + `</string>
    <string>serve</string>
    <string>-root</string><string>` + esc(a.Root) + `</string>
    <string>-runner-root</string><string>` + esc(a.RunnerRoot) + `</string>` + manifest + `
  </array>
  <key>EnvironmentVariables</key><dict><key>PATH</key><string>` + esc(a.Path) + `</string></dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>StandardOutPath</key><string>` + logf + `</string>
  <key>StandardErrorPath</key><string>` + logf + `</string>
</dict>
</plist>
`
}

// Install copies the binary to Bin, writes the plist, replaces any running agent (devci's or
// local-ci-serve's) and waits up to 5s for the new one to answer at URL.
func (a *Agent) Install() error {
	if err := copyExe(a.Exe, a.Bin); err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "devci: copied %s to %s\n", a.Exe, a.Bin)
	if err := os.MkdirAll(a.Agents, 0o755); err != nil {
		return err
	}
	if a.Workers == 0 {
		a.Workers = InstalledWorkers(a.plistPath(Label))
	}
	if a.PerRepo == 0 {
		a.PerRepo = installedInt(a.plistPath(Label), perRepoRe)
	}
	if err := os.WriteFile(a.plistPath(Label), []byte(a.Plist()), 0o644); err != nil {
		return err
	}
	for _, label := range []string{OldLabel, Label} {
		if err := a.bootout(label); err != nil {
			return err
		}
	}
	os.Remove(a.plistPath(OldLabel))
	if err := a.Launchctl("bootstrap", a.Domain, a.plistPath(Label)); err != nil {
		return fmt.Errorf("launchctl bootstrap: %w", err)
	}
	for i := 0; i < 10; i++ {
		if Healthy(a.URL) {
			fmt.Fprintf(a.Out, "devci: running at %s\n", a.URL)
			return nil
		}
		a.sleep()
	}
	return fmt.Errorf("started, but %s doesn't answer yet. Its log is %s", a.URL, filepath.Join(a.Root, "daemon.log"))
}

var (
	workersRe = regexp.MustCompile(`<string>-workers</string><string>(\d+)</string>`)
	perRepoRe = regexp.MustCompile(`<string>-per-repo</string><string>(\d+)</string>`)
)

// InstalledWorkers is the -workers value in the plist at path, or 0 when it has none.
func InstalledWorkers(path string) int { return installedInt(path, workersRe) }

// installedInt is the number re captures in the plist at path, or 0 when it has none.
func installedInt(path string, re *regexp.Regexp) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	m := re.FindSubmatch(data)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(string(m[1]))
	return n
}

// CleanPath drops PATH entries under a .claude folder. A Claude Code session puts per-session
// folders there, such as an rm guard, and a devci installed from that session would otherwise
// keep them for every run after the session ends.
func CleanPath(path string) string {
	var keep []string
	for _, dir := range filepath.SplitList(path) {
		if !strings.Contains(filepath.ToSlash(dir), "/.claude/") {
			keep = append(keep, dir)
		}
	}
	return strings.Join(keep, string(os.PathListSeparator))
}

// Stop removes devci's login item and stops the daemon.
func (a *Agent) Stop() error {
	if err := a.bootout(Label); err != nil {
		return err
	}
	os.Remove(a.plistPath(Label))
	fmt.Fprintln(a.Out, "devci: stopped. Pushes in local mode run make ci inline again.")
	return nil
}

// bootout stops label's agent, if it's loaded, and waits up to 10s for launchd to drop it.
// bootout returns before launchd lets go, and a bootstrap before that fails with
// "5: Input/output error".
func (a *Agent) bootout(label string) error {
	target := a.Domain + "/" + label
	if a.Launchctl("print", target) != nil {
		return nil
	}
	a.Launchctl("bootout", target)
	for i := 0; i < 20; i++ {
		if a.Launchctl("print", target) != nil {
			return nil
		}
		a.sleep()
	}
	return fmt.Errorf("launchd still has %s after 10s", target)
}

func (a *Agent) sleep() {
	if a.Wait == 0 {
		time.Sleep(500 * time.Millisecond)
	} else {
		time.Sleep(a.Wait)
	}
}

// copyExe copies the binary through a temporary file and a rename, so a running daemon keeps
// its old file until launchd restarts it.
func copyExe(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	if same, _ := filepath.EvalSymlinks(from); same == to {
		return nil
	}
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	tmp := to + ".tmp"
	if err := os.WriteFile(tmp, b, 0o755); err != nil {
		return err
	}
	return os.Rename(tmp, to)
}

// Healthy reports whether a devci answers /health at url.
func Healthy(url string) bool {
	c := http.Client{Timeout: time.Second}
	resp, err := c.Get(strings.TrimRight(url, "/") + "/health")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

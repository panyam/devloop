// Command forgemirror copies GitHub repos to GitLab and Forgejo hosts such
// as Codeberg. See README.md beside this file.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/panyam/devloop/forgemirror"
	"github.com/spf13/cobra"
)

const label = "com.panyam.forge-mirror"

func main() {
	var (
		configPath                                 string
		dryRun, overwrite, status, install, remove bool
		daily                                      bool
		only                                       string
		jobs                                       int
	)
	root := &cobra.Command{
		Use:   "forgemirror",
		Short: "Mirror GitHub repos to GitLab and Codeberg",
		Long: `forgemirror makes each mirror's branches and tags match GitHub's. GitHub is
the only source. A mirror ref that points at a commit GitHub never had stops
that mirror's sync until the commit reaches GitHub, or --overwrite drops it.

  forgemirror                        sync now
  forgemirror --dry-run              print what a sync would create, push and delete
  forgemirror --only o/name          sync one repo
  forgemirror --status               last run, counts, diverged and stale mirrors
  forgemirror --status --only o/name compare each ref with GitHub, live
  forgemirror --only o/name --overwrite
  forgemirror --daily                sync only if no clean run in 20 hours and online
  forgemirror --install              start --daily every hour through launchd`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if remove {
				return uninstallAgent()
			}
			abs, err := filepath.Abs(configPath)
			if err != nil {
				return err
			}
			cfg, err := forgemirror.LoadConfig(abs)
			if err != nil {
				return err
			}
			if install {
				return installAgent(abs)
			}
			if overwrite && only == "" {
				return fmt.Errorf("--overwrite needs --only owner/name")
			}
			if jobs > 0 {
				cfg.Jobs = jobs
			}
			if err := cfg.ResolveTokens(); err != nil {
				notify("Could not read a mirror token: " + err.Error())
				return err
			}
			st, err := forgemirror.OpenState(cfg.Cache)
			if err != nil {
				return err
			}
			r := &forgemirror.Runner{Config: cfg, Source: forgemirror.GitHub{}, State: st, Out: os.Stdout,
				Notify: notify, Forges: map[string]forgemirror.Forge{}}
			for _, t := range cfg.Targets {
				r.Forges[t.Name] = forgemirror.NewForge(t)
			}
			if status {
				return r.Status(only)
			}
			if daily {
				if due, why := r.Due(time.Now()); !due {
					// launchd starts us hourly, so stay quiet once the day's
					// run is done, and log one line when offline.
					if strings.HasPrefix(why, "offline") {
						fmt.Printf("%s skipped, %s\n", time.Now().Format("2006-01-02 15:04"), why)
					}
					return nil
				}
			}
			sum, err := r.Sync(forgemirror.Options{DryRun: dryRun, Only: only, Overwrite: overwrite})
			if err != nil {
				return err
			}
			if len(sum.Failures) > 0 {
				return fmt.Errorf("%d steps failed", len(sum.Failures))
			}
			return nil
		},
	}
	f := root.Flags()
	f.StringVar(&configPath, "config", forgemirror.DefaultConfigPath(), "config file ($FORGEMIRROR_CONFIG)")
	f.BoolVar(&dryRun, "dry-run", false, "print what a sync would create, push and delete")
	f.StringVar(&only, "only", "", "sync or show one repo (owner/name); skips deletions")
	f.BoolVar(&overwrite, "overwrite", false, "sync a diverged mirror anyway, dropping its extra commits (needs --only)")
	f.BoolVar(&status, "status", false, "show the last run and the mirrors that need attention")
	f.IntVar(&jobs, "jobs", 0, "repos to sync at a time (default: the config's jobs, else 4)")
	f.BoolVar(&daily, "daily", false, "sync only when no clean full run finished in the last 20 hours and every host resolves")
	f.BoolVar(&install, "install", false, "start --daily every hour through launchd")
	f.BoolVar(&remove, "uninstall", false, "remove the launchd agent")
	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}

func notify(msg string) {
	if runtime.GOOS != "darwin" {
		return
	}
	msg = strings.ReplaceAll(msg, `"`, `\"`)
	exec.Command("osascript", "-e", `display notification "`+msg+`" with title "forge mirror"`).Run()
}

func plistPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", label+".plist")
}

func installAgent(config string) error {
	if runtime.GOOS != "darwin" {
		return fmt.Errorf("--install writes a launchd agent, which needs macOS")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	logs := filepath.Join(home, "Library", "Logs", "forge-mirror")
	if err := os.MkdirAll(logs, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(plistPath()), 0o755); err != nil {
		return err
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key>
  <array><string>%s</string><string>--config</string><string>%s</string><string>--daily</string></array>
  <key>EnvironmentVariables</key>
  <dict><key>PATH</key><string>/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin</string></dict>
  <key>StartInterval</key><integer>3600</integer>
  <key>StandardOutPath</key><string>%s/launchd.log</string>
  <key>StandardErrorPath</key><string>%s/launchd.log</string>
</dict>
</plist>
`, label, exe, config, logs, logs)
	if err := os.WriteFile(plistPath(), []byte(plist), 0o644); err != nil {
		return err
	}
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	exec.Command("launchctl", "bootout", domain+"/"+label).Run()
	if out, err := exec.Command("launchctl", "bootstrap", domain, plistPath()).CombinedOutput(); err != nil {
		return fmt.Errorf("launchctl bootstrap: %v: %s", err, out)
	}
	fmt.Printf("installed: starts hourly, and syncs once a day when online. Run now with: launchctl kickstart %s/%s\n", domain, label)
	return nil
}

func uninstallAgent() error {
	exec.Command("launchctl", "bootout", fmt.Sprintf("gui/%d/%s", os.Getuid(), label)).Run()
	if err := os.Remove(plistPath()); err != nil && !os.IsNotExist(err) {
		return err
	}
	fmt.Println("uninstalled")
	return nil
}

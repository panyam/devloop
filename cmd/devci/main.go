// Command devci runs local-ci in the background. In CI_MODE=local the pre-push hook from
// panyam/ci-actions hands it each pushed commit and returns, instead of running make ci inline.
// It serves a dashboard at http://127.0.0.1:7317.
//
//	go install github.com/panyam/devloop/cmd/devci@latest
//	devci install [-workers N] [-per-repo N]  copies itself to ~/.cache/local-ci/serve/bin and
//	                starts at login (macOS). -workers sets how many runs go at once, and -per-repo
//	                how many one repo may hold. Without them the installed values stay, or the
//	                defaults: 3 workers, and half of them per repo
//	devci status    says whether it answers, and what it's running
//	devci stop      stops it and removes the login item
//	devci add [owner/name]     clones a repo for the daemon; with no name, the current folder's
//	devci remove owner/name    forgets a repo and deletes the daemon's clone
//	devci repos     lists the repos it has, and why each is or isn't watched
//	devci serve [-addr 127.0.0.1:7317] [-workers 3] [-per-repo N] [-root ~/.cache/local-ci/serve] [-runner-root dir]...
//
// LOCAL_CI_SERVE is the URL install and status check (default http://127.0.0.1:7317).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/panyam/devloop/dagbump"
	"github.com/panyam/devloop/devci"
	"github.com/panyam/devloop/devci/tree"
)

const usage = "usage: devci install [-workers N] [-per-repo N]|status|stop|add [owner/name]|remove owner/name|repos|serve [flags]"

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	cache := cacheDir()
	root := filepath.Join(cache, "local-ci", "serve")
	url := os.Getenv("LOCAL_CI_SERVE")
	if url == "" {
		url = "http://127.0.0.1:7317"
	}
	var err error
	switch os.Args[1] {
	case "serve":
		serve(cache, root, os.Args[2:])
	case "install":
		err = install(cache, root, url, os.Args[2:])
	case "status":
		err = status(url)
	case "stop":
		if runtime.GOOS == "darwin" {
			err = agent(cache, root, url).Stop()
		}
	case "add":
		err = add(url, os.Args[2:])
	case "remove":
		if len(os.Args) != 3 {
			fmt.Fprintln(os.Stderr, usage)
			os.Exit(2)
		}
		err = remove(url, os.Args[2])
	case "repos":
		err = repos(url)
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "devci:", err)
		os.Exit(1)
	}
}

// cacheDir is ${XDG_CACHE_HOME:-~/.cache}. local-ci.sh keeps its logs there on every OS, so
// devci does too.
func cacheDir() string {
	if c := os.Getenv("XDG_CACHE_HOME"); c != "" {
		return c
	}
	home, err := os.UserHomeDir()
	if err != nil {
		log.Fatal(err)
	}
	return filepath.Join(home, ".cache")
}

func agent(cache, root, url string) *devci.Agent {
	agents := os.Getenv("LOCAL_CI_LAUNCH_AGENTS")
	if agents == "" {
		home, _ := os.UserHomeDir()
		agents = filepath.Join(home, "Library", "LaunchAgents")
	}
	exe, _ := os.Executable()
	return &devci.Agent{
		Exe: exe, Bin: filepath.Join(root, "bin", "devci"), Root: root, RunnerRoot: filepath.Join(cache, "ci-actions"),
		Agents: agents, Path: devci.CleanPath(os.Getenv("PATH")), Manifest: dagbump.DefaultManifestPath(), Domain: fmt.Sprintf("gui/%d", os.Getuid()), URL: url, Out: os.Stdout,
		Launchctl: func(args ...string) error { return exec.Command("launchctl", args...).Run() },
	}
}

func install(cache, root, url string, args []string) error {
	fs := flag.NewFlagSet("devci install", flag.ContinueOnError)
	workers := fs.Int("workers", 0, "runs at once; 0 keeps the installed value, or the default of 3")
	perRepo := fs.Int("per-repo", 0, "runs one repo may hold at once; 0 keeps the installed value, or half of -workers")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return errors.New(usage)
	}
	if runtime.GOOS != "darwin" {
		exe, _ := os.Executable()
		fmt.Printf("devci: start it with `%s serve`, from a systemd user unit or a login script. Only macOS gets a login item.\n", exe)
		return nil
	}
	a := agent(cache, root, url)
	a.Workers = *workers
	a.PerRepo = *perRepo
	return a.Install()
}

// add asks the daemon to clone a repo. With no name it sends the current folder, whose origin
// names the repo and whose objects the clone copies.
func add(url string, args []string) error {
	req := map[string]string{}
	if len(args) > 1 {
		return errors.New(usage)
	}
	if len(args) == 1 {
		req["repo"] = args[0]
	} else {
		top, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
		if err != nil {
			return errors.New("not in a git repository; name the repo as owner/name")
		}
		origin, err := exec.Command("git", "remote", "get-url", "origin").Output()
		if err != nil {
			return errors.New("this repository has no origin")
		}
		req["repo"], req["dir"] = devci.RepoOf(string(origin)), strings.TrimSpace(string(top))
	}
	body, _ := json.Marshal(req)
	c := http.Client{Timeout: 10 * time.Minute} // a first clone of a big repo takes a while
	resp, err := c.Post(url+"/repos", "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(resp.Body)
		return errors.New(strings.TrimSpace(string(msg)))
	}
	var clone devci.Clone
	json.NewDecoder(resp.Body).Decode(&clone)
	fmt.Printf("devci: %s is cloned at %s\n", clone.Repo, clone.Dir)
	return nil
}

func remove(url, repo string) error {
	req, _ := http.NewRequest("DELETE", url+"/repos/"+repo, nil)
	c := http.Client{Timeout: time.Minute}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		msg, _ := io.ReadAll(resp.Body)
		return errors.New(strings.TrimSpace(string(msg)))
	}
	fmt.Printf("devci: removed %s\n", repo)
	return nil
}

func repos(url string) error {
	c := http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get(url + "/repos")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var list []devci.RepoStatus
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return err
	}
	for _, r := range list {
		if r.Watched {
			fmt.Printf("%s  watched, %s in %s\n", r.Repo, r.Branch, r.Dir)
		} else {
			fmt.Printf("%s  not watched: %s\n", r.Repo, r.Why)
		}
	}
	return nil
}

func status(url string) error {
	if !devci.Healthy(url) {
		return fmt.Errorf("not running at %s", url)
	}
	c := http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get(url + "/runs")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var jobs []devci.Job
	if err := json.NewDecoder(resp.Body).Decode(&jobs); err != nil {
		return err
	}
	var live []devci.Job
	for _, j := range jobs {
		if !j.Done() {
			live = append(live, j)
		}
	}
	fmt.Printf("devci: running at %s, %d unfinished\n", url, len(live))
	for _, j := range live {
		sha := j.SHA
		if len(sha) > 12 {
			sha = sha[:12]
		}
		fmt.Printf("  #%d %s %s %s %s\n", j.ID, j.Repo, j.Branch, sha, j.State)
	}
	return nil
}

func serve(cache, defaultRoot string, args []string) {
	fs := flag.NewFlagSet("devci serve", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:7317", "where to listen; loopback only")
	workers := fs.Int("workers", 3, "runs at once")
	perRepo := fs.Int("per-repo", 0, "runs one repo may hold at once; 0 means half of -workers, rounded up")
	overflowAfter := fs.Duration("overflow-after", 5*time.Minute, "send a push run queued this long to GitHub Actions, in a public repo whose workflows opt in; 0 keeps runs local")
	keep := fs.Int("keep", 500, "finished runs to keep; older ones go with their logs and artifacts")
	keepDays := fs.Int("keep-days", 180, "days runs.db keeps a finished run's record and steps")
	url := fs.String("url", "http://localci:7317", "where the dashboard answers, for check runs' details links")
	watchEvery := fs.Duration("watch-every", time.Minute, "how often to check local-mode repos' default branches for new heads; 0 turns it off")
	root := fs.String("root", defaultRoot, "state, logs and worktrees")
	manifest := fs.String("manifest", dagbump.DefaultManifestPath(), "dagbump's manifest, for /tree ($DAGBUMP_MANIFEST)")
	treeEvery := fs.Duration("tree-every", time.Minute, "how often /tree rereads dagbump's graph from the clones")
	var runnerRoots []string
	fs.Func("runner-root", "a folder whose local-ci.sh may run; repeatable. Default "+filepath.Join(cache, "ci-actions")+". Add a ci-actions checkout to test it with LOCAL_CI_HOME", func(v string) error {
		runnerRoots = append(runnerRoots, v)
		return nil
	})
	fs.Parse(args)

	// /enqueue runs the script it's given, so only this machine may reach it.
	host, _, err := net.SplitHostPort(*addr)
	if ip := net.ParseIP(host); err != nil || (host != "localhost" && (ip == nil || !ip.IsLoopback())) {
		log.Fatalf("devci: -addr %s isn't a loopback address", *addr)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// A GitHub App saved by the setup page makes each run post a check run too.
	app, err := devci.LoadApp(filepath.Join(*root, "app"))
	if err != nil {
		log.Fatalf("devci: reading the GitHub App: %v", err)
	}
	q, err := devci.New(devci.Options{Root: *root, Workers: *workers, PerRepo: *perRepo, OverflowAfter: *overflowAfter, RunnerRoots: runnerRoots, Keep: *keep, KeepDays: *keepDays, App: app, URL: *url}, devci.GH{App: app})
	if err != nil {
		log.Fatal(err)
	}
	q.Start(ctx)
	if *watchEvery > 0 {
		q.Watch(ctx, *watchEvery)
	}
	// /tree draws dagbump's graph with each repo's CI. The graph rebuilds every scan interval.
	t := &tree.Server{Runs: q, Manifest: *manifest}
	go t.Every(*treeEvery, ctx.Done())
	mux := http.NewServeMux()
	mux.Handle("/tree", devci.Guard(t.Handler()))
	mux.Handle("/tree.json", devci.Guard(t.Handler()))
	mux.Handle("/tree/", devci.Guard(t.Handler()))
	mux.Handle("/", devci.Handler(q))
	srv := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shut)
	}()
	fmt.Printf("devci: http://%s, %d workers, state in %s\n", *addr, *workers, *root)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	q.Wait()
}

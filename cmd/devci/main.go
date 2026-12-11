// Command devci runs local-ci in the background. In CI_MODE=local the pre-push hook from
// panyam/ci-actions hands it each pushed commit and returns, instead of running make ci inline.
// It serves a dashboard at http://127.0.0.1:7317.
//
//	go install github.com/panyam/devloop/cmd/devci@latest
//	devci install   copies itself to ~/.cache/local-ci/serve/bin and starts at login (macOS)
//	devci status    says whether it answers, and what it's running
//	devci stop      stops it and removes the login item
//	devci serve [-addr 127.0.0.1:7317] [-workers 3] [-root ~/.cache/local-ci/serve] [-runner-root dir]...
//
// LOCAL_CI_SERVE is the URL install and status check (default http://127.0.0.1:7317).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/panyam/devloop/dagbump"
	"github.com/panyam/devloop/devci"
	"github.com/panyam/devloop/devci/tree"
)

const usage = "usage: devci install|status|stop|serve [flags]"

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
		err = install(cache, root, url)
	case "status":
		err = status(url)
	case "stop":
		if runtime.GOOS == "darwin" {
			err = agent(cache, root, url).Stop()
		}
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
		Agents: agents, Path: os.Getenv("PATH"), Manifest: dagbump.DefaultManifestPath(), Domain: fmt.Sprintf("gui/%d", os.Getuid()), URL: url, Out: os.Stdout,
		Launchctl: func(args ...string) error { return exec.Command("launchctl", args...).Run() },
	}
}

func install(cache, root, url string) error {
	if runtime.GOOS != "darwin" {
		exe, _ := os.Executable()
		fmt.Printf("devci: start it with `%s serve`, from a systemd user unit or a login script. Only macOS gets a login item.\n", exe)
		return nil
	}
	return agent(cache, root, url).Install()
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
	keep := fs.Int("keep", 500, "finished runs to keep; older ones go with their logs and artifacts")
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
	q, err := devci.New(devci.Options{Root: *root, Workers: *workers, RunnerRoots: runnerRoots, Keep: *keep, App: app, URL: *url}, devci.GH{App: app})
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

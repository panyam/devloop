// Command local-ci-serve runs local-ci in the background (panyam/ci-actions#39). In CI_MODE=local
// the pre-push hook hands it each pushed commit and returns, instead of running make ci inline.
// It serves a dashboard at http://127.0.0.1:7317.
//
//	go install github.com/panyam/ci-actions/local-ci/cmd/local-ci-serve@latest
//	local-ci-serve [-addr 127.0.0.1:7317] [-workers 3] [-root ~/.cache/local-ci/serve] [-runner-root dir]...
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/panyam/ci-actions/local-ci/serve"
)

func main() {
	// local-ci.sh keeps its logs under ${XDG_CACHE_HOME:-~/.cache} on every OS, so the daemon does too.
	cache := os.Getenv("XDG_CACHE_HOME")
	if cache == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			log.Fatal(err)
		}
		cache = filepath.Join(home, ".cache")
	}
	addr := flag.String("addr", "127.0.0.1:7317", "where to listen; loopback only")
	workers := flag.Int("workers", 3, "runs at once")
	keep := flag.Int("keep", 500, "finished runs to keep; older ones go with their logs and artifacts")
	url := flag.String("url", "http://localci:7317", "where the dashboard answers, for check runs' details links")
	watchEvery := flag.Duration("watch-every", time.Minute, "how often to check local-mode repos' default branches for new heads; 0 turns it off")
	root := flag.String("root", filepath.Join(cache, "local-ci", "serve"), "state, logs and worktrees")
	var runnerRoots []string
	flag.Func("runner-root", "a folder whose local-ci.sh may run; repeatable. Default "+filepath.Join(cache, "ci-actions")+". Add a ci-actions checkout to test it with LOCAL_CI_HOME", func(v string) error {
		runnerRoots = append(runnerRoots, v)
		return nil
	})
	flag.Parse()

	// /enqueue runs the script it's given, so only this machine may reach it.
	host, _, err := net.SplitHostPort(*addr)
	if ip := net.ParseIP(host); err != nil || (host != "localhost" && (ip == nil || !ip.IsLoopback())) {
		log.Fatalf("local-ci-serve: -addr %s isn't a loopback address", *addr)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// A GitHub App saved by the setup page makes each run post a check run too.
	app, err := serve.LoadApp(filepath.Join(*root, "app"))
	if err != nil {
		log.Fatalf("local-ci-serve: reading the GitHub App: %v", err)
	}
	q, err := serve.New(serve.Options{Root: *root, Workers: *workers, RunnerRoots: runnerRoots, Keep: *keep, App: app, URL: *url}, serve.GH{})
	if err != nil {
		log.Fatal(err)
	}
	q.Start(ctx)
	if *watchEvery > 0 {
		q.Watch(ctx, *watchEvery)
	}
	srv := &http.Server{Addr: *addr, Handler: serve.Handler(q), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shut)
	}()
	fmt.Printf("local-ci-serve: http://%s, %d workers, state in %s\n", *addr, *workers, *root)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	q.Wait()
}

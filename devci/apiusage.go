package devci

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

// APIUsage counts the daemon's GitHub API calls by kind and by whose rate limit they use: "user"
// for gh's login, "app" for the GitHub App's installation token. GitHub reports only the total
// per token, so this is how to tell which calls use it up.
type APIUsage struct {
	mu    sync.Mutex
	since time.Time
	calls map[string]int
}

var apiUsage = &APIUsage{since: time.Now(), calls: map[string]int{}}

func (u *APIUsage) add(kind, via string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.calls[kind+" "+via]++
}

// Snapshot returns when counting started and the counts so far, keyed "<kind> <user|app>".
func (u *APIUsage) Snapshot() (time.Time, map[string]int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := make(map[string]int, len(u.calls))
	for k, v := range u.calls {
		out[k] = v
	}
	return u.since, out
}

// logAPIUsage logs the calls made in each interval, busiest kind first, until ctx is done.
func logAPIUsage(ctx context.Context, every time.Duration) {
	_, last := apiUsage.Snapshot()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		_, now := apiUsage.Snapshot()
		type kv struct {
			k string
			n int
		}
		var rows []kv
		total := map[string]int{}
		for k, v := range now {
			if d := v - last[k]; d > 0 {
				rows = append(rows, kv{k, d})
				total[k[strings.LastIndex(k, " ")+1:]] += d
			}
		}
		last = now
		if len(rows) == 0 {
			continue
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].n > rows[j].n })
		parts := make([]string, len(rows))
		for i, r := range rows {
			parts[i] = fmt.Sprintf("%s %d", r.k, r.n)
		}
		log.Printf("devci: GitHub API calls in the last %s: user %d, app %d (%s)", every, total["user"], total["app"], strings.Join(parts, ", "))
	}
}

// api runs `gh api` with args and counts the call as kind. A read on a repo the App can get an
// installation token for uses that token, so it draws on the App's rate limit and not the
// user's; a 403 from the App, which lacks a permission, retries with gh's login. Writes always
// use gh's login. It returns stdout, and on an error the error carries stderr.
func (g GH) api(ctx context.Context, kind, repo string, read bool, stdin io.Reader, args ...string) ([]byte, error) {
	if read && g.App != nil {
		if tok, err := g.App.token(repo); err == nil {
			out, err := runGH(ctx, tok, stdin, args)
			apiUsage.add(kind, "app")
			if err == nil || !strings.Contains(err.Error(), "HTTP 403") {
				return out, err
			}
			g.App.noteDenied(repo, kind, err)
		}
	}
	out, err := runGH(ctx, "", stdin, args)
	apiUsage.add(kind, "user")
	return out, err
}

func runGH(ctx context.Context, token string, stdin io.Reader, args []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "gh", append([]string{"api"}, args...)...)
	if token != "" {
		cmd.Env = append(os.Environ(), "GH_TOKEN="+token)
	}
	cmd.Stdin = stdin
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return out.Bytes(), fmt.Errorf("%w: %s", err, strings.TrimSpace(errb.String()))
	}
	return out.Bytes(), nil
}

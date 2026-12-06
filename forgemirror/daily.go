package forgemirror

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DailyGap is how long after a clean full run Due waits before it says
// another run is due. It is under a day so the run time can drift.
const DailyGap = 20 * time.Hour

// Due reports whether a --daily start should sync now, and why not. A
// laptop is often asleep or offline at a fixed hour, so launchd starts
// forgemirror every hour and Due picks the first start with a network:
// no clean full run in DailyGap, and github.com plus every target host
// resolve.
func (r *Runner) Due(now time.Time) (bool, string) {
	if at, ok := r.State.LastClean(); ok && now.Sub(at) < DailyGap {
		return false, "synced at " + at.Format("2006-01-02 15:04")
	}
	resolve := r.Resolve
	if resolve == nil {
		resolve = func(host string) error {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, err := net.DefaultResolver.LookupHost(ctx, host)
			return err
		}
	}
	hosts := []string{"github.com"}
	for _, t := range r.Config.Targets {
		hosts = append(hosts, t.Host)
	}
	for _, h := range hosts {
		if err := resolve(h); err != nil {
			return false, fmt.Sprintf("offline: %s does not resolve", h)
		}
	}
	return true, ""
}

// offlineText is what git and gh print when they can't reach a host.
var offlineText = []string{
	"could not resolve host", "failed to connect to", "couldn't connect to server",
	"connection timed out", "network is unreachable", "no route to host",
	"no such host", "error connecting to",
}

// isOffline reports whether err came from the network rather than from the
// forge, such as a DNS failure or a refused connection.
func isOffline(err error) bool {
	var dns *net.DNSError
	var op *net.OpError
	if errors.As(err, &dns) || errors.As(err, &op) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, s := range offlineText {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// WriteLastClean records when a full run finished with no failure that
// came from the network.
func (s *State) WriteLastClean(at time.Time) error {
	return os.WriteFile(filepath.Join(s.Dir, "last-clean"), []byte(at.Format(time.RFC3339)+"\n"), 0o644)
}

// LastClean returns when the last clean full run finished.
func (s *State) LastClean() (time.Time, bool) {
	data, err := os.ReadFile(filepath.Join(s.Dir, "last-clean"))
	if err != nil {
		return time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339, strings.TrimSpace(string(data)))
	return at, err == nil
}

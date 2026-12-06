package forgemirror

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestDueOncePerDay(t *testing.T) {
	fx := newFixture(t)
	fx.r.Resolve = func(string) error { return nil }
	fx.repo(t, "pub", false)
	now := time.Now()
	if due, why := fx.r.Due(now); !due {
		t.Fatalf("a cache with no run is not due: %s", why)
	}
	fx.sync(t, Options{})
	if due, _ := fx.r.Due(now.Add(time.Hour)); due {
		t.Error("due again an hour after a clean run")
	}
	if due, why := fx.r.Due(now.Add(DailyGap + time.Minute)); !due {
		t.Errorf("not due a day after the last clean run: %s", why)
	}
}

func TestDueSkipsWhenAHostDoesNotResolve(t *testing.T) {
	fx := newFixture(t)
	var asked []string
	fx.r.Resolve = func(host string) error {
		asked = append(asked, host)
		if host == "berg.test" {
			return errors.New("no such host")
		}
		return nil
	}
	due, why := fx.r.Due(time.Now())
	if due || !strings.Contains(why, "berg.test") {
		t.Errorf("due = %v, %q; want not due, naming berg.test", due, why)
	}
	if got := strings.Join(asked, " "); got != "github.com lab.test berg.test" {
		t.Errorf("resolved %q", got)
	}
}

// A run that lost the network partway through doesn't count as the day's
// run, so the next hourly start tries again.
func TestOfflineRunStaysDue(t *testing.T) {
	fx := newFixture(t)
	fx.r.Resolve = func(string) error { return nil }
	fx.repo(t, "pub", false)
	fx.lab.offline = true
	sum := fx.sync(t, Options{})
	if sum.Offline == 0 {
		t.Fatalf("no failure counted as offline: %s %v\n%s", sum, sum.Failures, fx.out)
	}
	if due, why := fx.r.Due(time.Now()); !due {
		t.Errorf("not due after a run that lost the network: %s", why)
	}
	// A failure with the network up still counts as the day's run.
	fx.lab.offline = false
	fx.sync(t, Options{})
	if due, _ := fx.r.Due(time.Now()); due {
		t.Error("due after a clean run")
	}
}

func TestIsOffline(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{fmt.Errorf("git push: exit status 128: fatal: unable to access 'https://gitlab.com/x.git/': Could not resolve host: gitlab.com"), true},
		{fmt.Errorf("git push: exit status 128: fatal: unable to access 'https://gitlab.com/x.git/': Failed to connect to gitlab.com port 443"), true},
		{fmt.Errorf("git push: exit status 1: ! [remote rejected] main -> main (pre-receive hook declined)"), false},
		{fmt.Errorf("POST /user/repos: HTTP 413: quota exceeded"), false},
	} {
		if got := isOffline(c.err); got != c.want {
			t.Errorf("isOffline(%q) = %v, want %v", c.err, got, c.want)
		}
	}
}

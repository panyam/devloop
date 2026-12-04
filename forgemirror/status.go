package forgemirror

import (
	"fmt"
	"strings"
	"time"
)

// StaleAfter is how old a mirror's last sync may be before Status lists it.
const StaleAfter = 48 * time.Hour

// Status prints the last full run, how many repos each target mirrors,
// diverged mirrors and mirrors not synced within StaleAfter. With only
// (owner/name) it also compares each of that repo's mirror refs with
// GitHub, live.
func (r *Runner) Status(only string) error {
	if last := r.State.LastRun(); last != "" {
		r.logf("last run: %s", strings.TrimRight(last, "\n"))
	} else {
		r.logf("no full run recorded yet")
	}
	repos, byName, err := r.list()
	if err != nil {
		return err
	}
	total, have := map[string]int{}, map[string]int{}
	var blocked, stale []string
	for _, repo := range repos {
		full := repo.FullName()
		if only != "" && full != only {
			continue
		}
		for _, t := range r.Config.targetsFor(repo) {
			total[t.Name]++
			if !r.State.Has(t.Name, full) {
				continue
			}
			have[t.Name]++
			if refs := r.State.Diverged(t.Name, full); refs != nil {
				blocked = append(blocked, fmt.Sprintf("%s %s: %s", t.Name, full, strings.Join(refs, ", ")))
				continue
			}
			if at, ok := r.State.SyncedAt(t.Name, full); !ok || time.Since(at) > StaleAfter {
				stale = append(stale, fmt.Sprintf("%s %s, last synced %s", t.Name, full, r.syncedAt(t.Name, full)))
			}
		}
	}
	for _, t := range r.Config.Targets {
		if total[t.Name] > 0 {
			r.logf("%-9s %d of %d mirrored, %d waiting to be created", t.Name+":", have[t.Name], total[t.Name], total[t.Name]-have[t.Name])
		}
	}
	if len(blocked) > 0 {
		r.logf("diverged, so not synced until fixed:")
		for _, b := range blocked {
			r.logf("  %s", b)
		}
	}
	if len(stale) > 0 {
		r.logf("not synced in 2 days:")
		for _, s := range stale {
			r.logf("  %s", s)
		}
	}
	if only == "" {
		return nil
	}

	repo, ok := byName[only]
	if !ok {
		return fmt.Errorf("%s: not on GitHub, or a fork", only)
	}
	dir := r.State.RepoDir(repo.Owner, repo.Name)
	if err := fetch(dir, r.Source.URL(repo.Owner, repo.Name)); err != nil {
		return fmt.Errorf("fetching %s from GitHub: %w", only, err)
	}
	mine, err := localRefs(dir)
	if err != nil {
		return err
	}
	r.logf("%s (%s):", only, visibility(repo.Private))
	wanted := map[string]bool{}
	for _, t := range r.Config.targetsFor(repo) {
		wanted[t.Name] = true
	}
	for _, t := range r.Config.Targets {
		switch {
		case !wanted[t.Name]:
			r.logf("  %s: not mirrored here", t.Name)
			continue
		case !r.State.Has(t.Name, only):
			r.logf("  %s: not created yet", t.Name)
			continue
		}
		theirs, err := remoteRefs(t, dir, t.mirrorURL(repo.Owner, repo.Name))
		if err != nil {
			r.logf("  %s: could not list refs: %v", t.Name, err)
			continue
		}
		diffs := classify(dir, r.State.Record(t.Name, only), mine, theirs)
		verdict := "same as GitHub"
		if len(diffs) > 0 {
			verdict = "differs from GitHub"
		}
		r.logf("  %s: last synced %s, %s", t.Name, r.syncedAt(t.Name, only), verdict)
		for _, d := range diffs {
			if d.Kind.Blocks() {
				r.logf("    %s (blocks sync)", d)
			} else {
				r.logf("    %s", d)
			}
		}
	}
	return nil
}

func (r *Runner) syncedAt(target, repo string) string {
	if at, ok := r.State.SyncedAt(target, repo); ok {
		return at.Format("2006-01-02 15:04")
	}
	return "never"
}

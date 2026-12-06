package forgemirror

import (
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

// Runner syncs mirrors. Build one with the config's targets resolved, then
// call Sync or Status.
type Runner struct {
	Config *Config
	Source Source
	// Forges holds each target's client, keyed by target name.
	Forges map[string]Forge
	State  *State
	Out    io.Writer
	// Notify shows a desktop notification. Nil means none.
	Notify func(string)
	// Batch is how many refs one push sends (default 25). Codeberg answers
	// 504 to one push of a few hundred refs.
	Batch int
	// Resolve looks up a host for Due. Nil means the system resolver.
	Resolve func(host string) error

	mu sync.Mutex
}

// Options are a sync's flags.
type Options struct {
	DryRun bool
	// Only limits the sync to one repo (owner/name), and skips deletions.
	Only string
	// Overwrite syncs a diverged mirror anyway. It needs Only.
	Overwrite bool
}

// Summary counts what a sync did.
type Summary struct {
	Synced, Created, Deferred, Deleted int
	// Diverged lists "<target> <owner>/<name>" for mirrors the guard skipped.
	Diverged []string
	// Failures lists the steps that failed, such as "push gitlab o/n".
	Failures []string
	// Offline counts the failures that came from the network.
	Offline int
}

func (s Summary) String() string {
	return fmt.Sprintf("synced %d, created %d, deferred %d, deleted %d, diverged %d, failed %d",
		s.Synced, s.Created, s.Deferred, s.Deleted, len(s.Diverged), len(s.Failures))
}

func (r *Runner) logf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fmt.Fprintf(r.Out, format+"\n", args...)
}

func (r *Runner) notify(msg string) {
	if r.Notify != nil {
		r.Notify(msg)
	}
}

// list reads every owner's repos. Any failure stops the run before
// anything is deleted, since a missing repo would look deleted.
func (r *Runner) list() ([]SourceRepo, map[string]SourceRepo, error) {
	var all []SourceRepo
	byName := map[string]SourceRepo{}
	for _, owner := range r.Config.Owners {
		repos, err := r.Source.List(owner)
		if err != nil {
			return nil, nil, err
		}
		for _, repo := range repos {
			all = append(all, repo)
			byName[repo.FullName()] = repo
		}
	}
	return all, byName, nil
}

// Sync creates missing mirrors (up to MaxNew), pushes every mirror up to
// date, then deletes mirrors whose GitHub repo is gone. It returns an error
// only when it could not list GitHub; failed steps go in the summary.
func (r *Runner) Sync(opts Options) (Summary, error) {
	var sum Summary
	if opts.Overwrite && opts.Only == "" {
		return sum, fmt.Errorf("overwrite needs a single repo")
	}
	repos, byName, err := r.list()
	if err != nil {
		r.notify("Could not list repos on GitHub.")
		return sum, err
	}
	head := fmt.Sprintf("%s %d repos on GitHub", time.Now().Format("2006-01-02 15:04"), len(repos))
	if opts.DryRun {
		head += ", dry run"
	}
	r.logf("%s", head)

	slots := *r.Config.MaxNew
	jobs := make(chan SourceRepo)
	var wg sync.WaitGroup
	for i := 0; i < r.Config.Jobs; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for repo := range jobs {
				r.syncRepo(repo, opts, &slots, &sum)
			}
		}()
	}
	for _, repo := range repos {
		if opts.Only != "" && repo.FullName() != opts.Only {
			continue
		}
		jobs <- repo
	}
	close(jobs)
	wg.Wait()

	if opts.Only == "" {
		r.deletions(byName, opts, &sum)
	}

	r.logf("%s", sum)
	for _, f := range sum.Failures {
		r.logf("  failed: %s", f)
	}
	if !opts.DryRun && opts.Only == "" {
		text := time.Now().Format("2006-01-02 15:04") + ": " + sum.String() + "\n"
		for _, f := range sum.Failures {
			text += "  failed: " + f + "\n"
		}
		if err := r.State.WriteLastRun(text); err != nil {
			r.logf("writing last-run: %v", err)
		}
		if sum.Offline == 0 {
			if err := r.State.WriteLastClean(time.Now()); err != nil {
				r.logf("writing last-clean: %v", err)
			}
		}
	}
	if len(sum.Diverged) > 0 {
		r.notify(fmt.Sprintf("%d mirrors have commits GitHub lacks and were not synced. Run forgemirror --status.", len(sum.Diverged)))
	}
	if len(sum.Failures) > 0 {
		r.notify(fmt.Sprintf("%d mirror steps failed; see the log.", len(sum.Failures)))
	}
	return sum, nil
}

// fail records a failed step, and counts it as offline when the network
// caused it.
func (s *Summary) fail(step string, err error) {
	s.Failures = append(s.Failures, step)
	if isOffline(err) {
		s.Offline++
	}
}

// update applies f to the summary under the runner's lock.
func (r *Runner) update(f func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f()
}

func (r *Runner) syncRepo(repo SourceRepo, opts Options, slots *int, sum *Summary) {
	targets := r.Config.targetsFor(repo)
	if len(targets) == 0 {
		return
	}
	full := repo.FullName()
	desc := "Mirror of https://github.com/" + full
	if d := strings.Join(strings.Fields(repo.Description), " "); d != "" {
		desc += ". " + d
	}
	if rs := []rune(desc); len(rs) > 250 {
		desc = string(rs[:250])
	}
	fail := func(step string, err error) {
		r.logf("  %s: %v", step, err)
		r.update(func() { sum.fail(step, err) })
	}

	var ready []*Target
	found := map[string]Mirror{}
	created := false
	for _, t := range targets {
		f := r.Forges[t.Name]
		m, err := f.Get(repo.Owner, repo.Name)
		switch {
		case err == nil:
			if m.Private != repo.Private {
				if opts.DryRun {
					r.logf("  would make %s %s %s", t.Name, full, visibility(repo.Private))
				} else if err := f.SetPrivate(repo.Owner, repo.Name, repo.Private); err != nil {
					fail(t.Name+" "+full, err)
				}
			}
			found[t.Name] = m
			ready = append(ready, t)
		case errors.Is(err, ErrNotFound):
			if !created {
				ok := false
				r.update(func() {
					if *slots > 0 {
						*slots--
						ok = true
					}
				})
				if !ok {
					r.update(func() { sum.Deferred++ })
					continue
				}
				created = true
			}
			if opts.DryRun {
				r.logf("  would create %s %s", t.Name, full)
			} else if err := f.Create(repo.Owner, repo.Name, repo.Private, desc, "https://github.com/"+full); err != nil {
				fail(t.Name+" "+full, err)
				continue
			}
			ready = append(ready, t)
		default:
			fail(t.Name+" "+full, err)
		}
	}
	if created {
		r.update(func() { sum.Created++ })
	}
	if len(ready) == 0 {
		return
	}
	if opts.DryRun {
		names := make([]string, len(ready))
		for i, t := range ready {
			names[i] = t.Name
		}
		r.logf("  would push %s to %s", full, strings.Join(names, ", "))
		return
	}
	dir := r.State.RepoDir(repo.Owner, repo.Name)
	if err := fetch(dir, r.Source.URL(repo.Owner, repo.Name)); err != nil {
		fail("fetch "+full, err)
		return
	}
	mine, err := localRefs(dir)
	if err != nil {
		fail("fetch "+full, err)
		return
	}
	r.update(func() { sum.Synced++ })
	if len(mine) == 0 {
		return // an empty repo has nothing to push
	}
	for _, t := range ready {
		blocked, err := r.push(t, repo, found[t.Name], mine, opts.Overwrite)
		switch {
		case err != nil:
			fail("push "+t.Name+" "+full, err)
		case len(blocked) > 0:
			parts := make([]string, len(blocked))
			for i, d := range blocked {
				parts[i] = d.String()
			}
			r.logf("  diverged %s %s, not synced: %s", t.Name, full, strings.Join(parts, ", "))
			r.update(func() { sum.Diverged = append(sum.Diverged, t.Name+" "+full) })
		default:
			if err := r.State.Add(t.Name, full); err != nil {
				fail("state "+t.Name+" "+full, err)
			}
		}
	}
}

// push makes t's mirror match mine, and its default branch match GitHub's.
// When the mirror holds commits GitHub never had, it pushes nothing and
// returns those refs, unless overwrite. m is the mirror as Get read it,
// or zero for a mirror this run created.
func (r *Runner) push(t *Target, repo SourceRepo, m Mirror, mine map[string]string, overwrite bool) ([]Diff, error) {
	full := repo.FullName()
	dir := r.State.RepoDir(repo.Owner, repo.Name)
	url := t.mirrorURL(repo.Owner, repo.Name)
	theirs, err := remoteRefs(t, dir, url)
	if err != nil {
		return nil, err
	}
	diffs := classify(dir, r.State.Record(t.Name, full), mine, theirs)
	if blocked := blocking(diffs); len(blocked) > 0 && !overwrite {
		return blocked, r.State.WriteDiverged(t.Name, full, blocked)
	}
	if rewrites(diffs) {
		if err := r.Forges[t.Name].Unprotect(repo.Owner, repo.Name); err != nil {
			return nil, err
		}
	}
	// The forge refuses to delete its default branch, so when GitHub's
	// default already exists on the mirror, move the default before the
	// push prunes the old one. Otherwise set it once the push creates it.
	want := repo.DefaultBranch
	setDefault := want != "" && m.DefaultBranch != want && mine["refs/heads/"+want] != ""
	if setDefault && theirs["refs/heads/"+want] != "" {
		if err := r.Forges[t.Name].SetDefaultBranch(repo.Owner, repo.Name, want); err != nil {
			return nil, err
		}
		setDefault = false
	}
	var stale []string
	for ref, sha := range mine {
		if theirs[ref] != sha {
			stale = append(stale, ref)
		}
	}
	sort.Strings(stale)
	batch := r.Batch
	if batch <= 0 {
		batch = 25
	}
	for i := 0; i < len(stale); i += batch {
		args := []string{"push", "-q", url}
		for _, ref := range stale[i:min(i+batch, len(stale))] {
			args = append(args, "+"+ref+":"+ref)
		}
		if _, err := mirrorGit(t, dir, args...); err != nil {
			return nil, err
		}
	}
	if setDefault {
		if err := r.Forges[t.Name].SetDefaultBranch(repo.Owner, repo.Name, want); err != nil {
			return nil, err
		}
	}
	if _, err := mirrorGit(t, dir, "push", "-q", "--prune", url, "+refs/heads/*:refs/heads/*", "+refs/tags/*:refs/tags/*"); err != nil {
		return nil, err
	}
	return nil, r.State.WriteRecord(t.Name, full, mine)
}

// deletions removes mirrors this tool created whose GitHub repo is gone or
// renamed, and mirrors on a public-only target whose repo turned private.
func (r *Runner) deletions(listed map[string]SourceRepo, opts Options, sum *Summary) {
	var doomed []Entry
	for _, e := range r.State.Entries() {
		t := r.Config.target(e.Target)
		if t == nil {
			continue
		}
		if repo, ok := listed[e.Repo]; ok {
			if t.PublicOnly && repo.Private {
				doomed = append(doomed, e)
			}
			continue
		}
		now, err := r.Source.Lookup(e.Repo)
		switch {
		case errors.Is(err, ErrNotFound):
			doomed = append(doomed, e)
		case err != nil:
			r.logf("  lookup %s: %v", e.Repo, err)
			if isOffline(err) {
				sum.Offline++
			}
		case now != e.Repo && r.State.Has(e.Target, now):
			doomed = append(doomed, e)
		}
	}
	if len(doomed) > r.Config.MaxDelete {
		r.logf("%d mirrors are due for deletion, more than %d; deleted none:", len(doomed), r.Config.MaxDelete)
		for _, e := range doomed {
			r.logf("  %s %s", e.Target, e.Repo)
		}
		r.notify(fmt.Sprintf("%d mirrors are due for deletion. None deleted; see the log.", len(doomed)))
		return
	}
	for _, e := range doomed {
		owner, name, _ := strings.Cut(e.Repo, "/")
		if opts.DryRun {
			r.logf("  would delete %s %s", e.Target, e.Repo)
			continue
		}
		if err := r.Forges[e.Target].Delete(owner, name); err != nil {
			r.logf("  delete %s %s: %v", e.Target, e.Repo, err)
			sum.fail("delete "+e.Target+" "+e.Repo, err)
			continue
		}
		r.logf("  deleted %s %s", e.Target, e.Repo)
		sum.Deleted++
		if err := r.State.Drop(e.Target, e.Repo); err != nil {
			sum.Failures = append(sum.Failures, "state "+e.Target+" "+e.Repo)
		}
	}
}

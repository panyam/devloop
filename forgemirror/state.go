package forgemirror

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// State is the cache folder. Its files keep the layout forge-mirror.sh used:
//
//	state               "<target> <owner>/<name>" per mirror this tool created;
//	                    only these are ever deleted
//	pushed/<t>/<o>/<n>  "sha<TAB>ref" per ref the last sync pushed; its mtime
//	                    is when that sync finished
//	diverged/<t>/<o>/<n> the refs that stopped the last sync, one per line
//	last-run            the summary of the last full run
//	last-clean          when the last full run with no network failure ended
//	repos/<o>/<n>.git   bare copies, fetched from GitHub only
type State struct {
	Dir string

	mu      sync.Mutex
	entries []Entry
}

// Entry is one line of the state file.
type Entry struct{ Target, Repo string }

// OpenState reads the state file in dir, creating the folder if needed.
func OpenState(dir string) (*State, error) {
	if err := os.MkdirAll(filepath.Join(dir, "repos"), 0o755); err != nil {
		return nil, err
	}
	s := &State{Dir: dir}
	data, err := os.ReadFile(filepath.Join(dir, "state"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if t, r, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			s.entries = append(s.entries, Entry{t, r})
		}
	}
	return s, nil
}

// Entries returns a copy of the state file's lines.
func (s *State) Entries() []Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Entry(nil), s.entries...)
}

// Has reports whether target holds a mirror of repo that this tool created.
func (s *State) Has(target, repo string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.indexOf(target, repo) >= 0
}

func (s *State) indexOf(target, repo string) int {
	for i, e := range s.entries {
		if e.Target == target && e.Repo == repo {
			return i
		}
	}
	return -1
}

// Add records a mirror. It is a no-op when the mirror is already recorded.
func (s *State) Add(target, repo string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.indexOf(target, repo) >= 0 {
		return nil
	}
	s.entries = append(s.entries, Entry{target, repo})
	return s.save()
}

// Drop forgets a mirror and its sync records.
func (s *State) Drop(target, repo string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.indexOf(target, repo); i >= 0 {
		s.entries = append(s.entries[:i], s.entries[i+1:]...)
	}
	os.Remove(s.path("pushed", target, repo))
	os.Remove(s.path("diverged", target, repo))
	return s.save()
}

func (s *State) save() error {
	var b strings.Builder
	for _, e := range s.entries {
		b.WriteString(e.Target + " " + e.Repo + "\n")
	}
	tmp := filepath.Join(s.Dir, "state.tmp")
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(s.Dir, "state"))
}

func (s *State) path(kind, target, repo string) string {
	return filepath.Join(s.Dir, kind, target, filepath.FromSlash(repo))
}

// RepoDir is the bare copy of owner/name.
func (s *State) RepoDir(owner, name string) string {
	return filepath.Join(s.Dir, "repos", owner, name+".git")
}

// Record returns the refs the last sync of repo to target pushed, or nil.
func (s *State) Record(target, repo string) map[string]string {
	data, err := os.ReadFile(s.path("pushed", target, repo))
	if err != nil {
		return nil
	}
	return parseRefs(string(data))
}

// WriteRecord saves refs as what the sync just pushed, and clears any
// divergence left by an earlier sync.
func (s *State) WriteRecord(target, repo string, refs map[string]string) error {
	p := s.path("pushed", target, repo)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(p, []byte(formatRefs(refs)), 0o644); err != nil {
		return err
	}
	os.Remove(s.path("diverged", target, repo))
	return nil
}

// SyncedAt is when the last sync of repo to target finished.
func (s *State) SyncedAt(target, repo string) (time.Time, bool) {
	fi, err := os.Stat(s.path("pushed", target, repo))
	if err != nil {
		return time.Time{}, false
	}
	return fi.ModTime(), true
}

// WriteDiverged saves the refs that stopped a sync.
func (s *State) WriteDiverged(target, repo string, diffs []Diff) error {
	p := s.path("diverged", target, repo)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	var b strings.Builder
	for _, d := range diffs {
		b.WriteString(d.String() + "\n")
	}
	return os.WriteFile(p, []byte(b.String()), 0o644)
}

// Diverged returns the refs that stopped the last sync of repo to target,
// or nil when it was not stopped.
func (s *State) Diverged(target, repo string) []string {
	data, err := os.ReadFile(s.path("diverged", target, repo))
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// WriteLastRun saves the summary of a full run.
func (s *State) WriteLastRun(text string) error {
	return os.WriteFile(filepath.Join(s.Dir, "last-run"), []byte(text), 0o644)
}

// LastRun returns the last full run's summary, or "".
func (s *State) LastRun() string {
	data, _ := os.ReadFile(filepath.Join(s.Dir, "last-run"))
	return string(data)
}

// parseRefs reads "sha<TAB>ref" lines, as ls-remote and for-each-ref print
// them. Peeled tag lines ("ref^{}") are dropped.
func parseRefs(text string) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		sha, ref, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok || strings.HasSuffix(ref, "^{}") {
			continue
		}
		m[ref] = sha
	}
	return m
}

func formatRefs(m map[string]string) string {
	lines := make([]string, 0, len(m))
	for ref, sha := range m {
		lines = append(lines, sha+"\t"+ref)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n") + "\n"
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

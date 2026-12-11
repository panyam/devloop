package devci

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Clone is devci's own clone of an onboarded repo (#114). A push names the folder it came from,
// but that folder can be a worktree or a scratch clone that's deleted later. devci copies
// objects from it and runs everything in its own clone.
type Clone struct {
	Repo  string    `json:"repo"`
	Dir   string    `json:"dir"`
	URL   string    `json:"url"`
	Added time.Time `json:"added"`
}

type cloneStore struct {
	mu    sync.Mutex
	repos map[string]Clone
	locks map[string]*sync.Mutex // one per repo, held while git changes its clone
}

// unsafeName matches what can't go in a clone's folder name, so a repo can't leave the repos
// folder.
var unsafeName = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

// RepoOf returns owner/name from a GitHub remote URL, as the pre-push hook reads it.
func RepoOf(url string) string {
	url = strings.TrimSuffix(strings.TrimSpace(url), ".git")
	for _, p := range []string{"https://", "http://", "ssh://git@"} {
		if strings.HasPrefix(url, p) {
			url = url[len(p):]
			_, url, _ = strings.Cut(url, "/")
			return url
		}
	}
	if _, rest, ok := strings.Cut(url, ":"); ok && strings.HasPrefix(url, "git@") {
		return rest
	}
	return url
}

func (q *Queue) clonesPath() string { return filepath.Join(q.opts.Root, "repos.json") }

func (q *Queue) loadClones() error {
	q.clones.repos = map[string]Clone{}
	b, err := os.ReadFile(q.clonesPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var list []Clone
	if err := json.Unmarshal(b, &list); err != nil {
		return fmt.Errorf("reading %s: %w", q.clonesPath(), err)
	}
	for _, c := range list {
		q.clones.repos[c.Repo] = c
	}
	return nil
}

func (q *Queue) saveClonesLocked() error {
	b, err := json.MarshalIndent(q.clonesLocked(), "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(q.opts.Root, 0o755); err != nil {
		return err
	}
	tmp := q.clonesPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, q.clonesPath())
}

func (q *Queue) clonesLocked() []Clone {
	out := make([]Clone, 0, len(q.clones.repos))
	for _, c := range q.clones.repos {
		out = append(out, c)
	}
	sort.Slice(out, func(i, k int) bool { return out[i].Repo < out[k].Repo })
	return out
}

// Clones lists the onboarded repos by name.
func (q *Queue) Clones() []Clone {
	q.clones.mu.Lock()
	defer q.clones.mu.Unlock()
	return q.clonesLocked()
}

func (q *Queue) cloneOf(repo string) (Clone, bool) {
	q.clones.mu.Lock()
	defer q.clones.mu.Unlock()
	c, ok := q.clones.repos[repo]
	return c, ok
}

// lockRepo serializes git commands that change repo's clone, such as two fetches at once.
func (q *Queue) lockRepo(repo string) func() {
	q.clones.mu.Lock()
	if q.clones.locks == nil {
		q.clones.locks = map[string]*sync.Mutex{}
	}
	l := q.clones.locks[repo]
	if l == nil {
		l = &sync.Mutex{}
		q.clones.locks[repo] = l
	}
	q.clones.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// gitDir returns the repository folder behind dir, which can be a worktree, or "" when dir
// isn't in a repository.
func gitDir(dir string) string {
	if dir == "" {
		return ""
	}
	out, err := git(dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// Onboard returns devci's clone of repo, and clones it first if there's none. from, when it's
// still a repository, gives the origin URL and lends its objects, so the first clone copies
// local objects. The clone keeps no link to from.
func (q *Queue) Onboard(repo, from string) (Clone, error) {
	name := strings.Trim(unsafeName.ReplaceAllString(repo, "_"), "_")
	if name == "" || strings.Trim(name, ".") == "" {
		return Clone{}, fmt.Errorf("%q isn't a repo name", repo)
	}
	unlock := q.lockRepo(repo)
	defer unlock()
	if c, ok := q.cloneOf(repo); ok && defaultBranch(c.Dir) != "" {
		return c, nil
	}
	ref := gitDir(from)
	url := ""
	if ref != "" {
		if out, err := git(ref, "remote", "get-url", "origin"); err == nil {
			url = strings.TrimSpace(out)
		}
	}
	if url == "" {
		url = "https://github.com/" + repo + ".git"
	}
	dir := filepath.Join(q.opts.Root, "repos", name)
	tmp := dir + ".tmp"
	os.RemoveAll(tmp)
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return Clone{}, err
	}
	args := []string{"clone", "-q"}
	if ref != "" {
		args = append(args, "--reference-if-able", ref, "--dissociate")
	}
	if out, err := git("", append(args, url, tmp)...); err != nil {
		os.RemoveAll(tmp)
		return Clone{}, fmt.Errorf("cloning %s: %s", url, strings.TrimSpace(out))
	}
	os.RemoveAll(dir)
	if err := os.Rename(tmp, dir); err != nil {
		return Clone{}, err
	}
	c := Clone{Repo: repo, Dir: dir, URL: url, Added: time.Now()}
	q.clones.mu.Lock()
	defer q.clones.mu.Unlock()
	q.clones.repos[repo] = c
	return c, q.saveClonesLocked()
}

// Offboard forgets repo and deletes devci's clone of it. A repo with an unfinished run is
// refused, since the run's worktree comes from that clone.
func (q *Queue) Offboard(repo string) error {
	for _, j := range q.Jobs() {
		if j.Repo == repo && !j.Done() {
			return fmt.Errorf("%s has run #%d in flight", repo, j.ID)
		}
	}
	unlock := q.lockRepo(repo)
	defer unlock()
	c, ok := q.cloneOf(repo)
	if !ok {
		return fmt.Errorf("%s isn't onboarded", repo)
	}
	if err := os.RemoveAll(c.Dir); err != nil {
		return err
	}
	q.clones.mu.Lock()
	defer q.clones.mu.Unlock()
	delete(q.clones.repos, repo)
	return q.saveClonesLocked()
}

// refresh fetches origin's branch and every tag into devci's clone of repo, and returns the
// branch's head. Tags pushed from another machine reach the clone this way.
func (q *Queue) refresh(repo, dir, branch string) (string, error) {
	unlock := q.lockRepo(repo)
	defer unlock()
	if out, err := git(dir, "fetch", "-q", "--tags", "origin", branch); err != nil {
		return "", fmt.Errorf("%s", strings.TrimSpace(out))
	}
	out, err := git(dir, "rev-parse", "refs/remotes/origin/"+branch)
	if err != nil {
		return "", fmt.Errorf("%s", strings.TrimSpace(out))
	}
	return strings.TrimSpace(out), nil
}

func hasCommit(dir, sha string) bool {
	_, err := git(dir, "cat-file", "-e", sha+"^{commit}")
	return err == nil
}

// cloneWith returns devci's clone of j's repo with j's commit in it. It onboards the repo on its
// first run. The commit comes from the folder that pushed when that folder still has it, as a
// main run's commit may not be on origin yet in tests, and otherwise from origin.
func (q *Queue) cloneWith(j *Job) (string, error) {
	c, err := q.Onboard(j.Repo, j.Dir)
	if err != nil {
		return "", err
	}
	unlock := q.lockRepo(j.Repo)
	defer unlock()
	if hasCommit(c.Dir, j.SHA) {
		return c.Dir, nil
	}
	if ref := gitDir(j.Dir); ref != "" && ref != gitDir(c.Dir) {
		git(c.Dir, "fetch", "-q", ref, j.SHA)
		if hasCommit(c.Dir, j.SHA) {
			return c.Dir, nil
		}
	}
	out, _ := git(c.Dir, "fetch", "-q", "--tags", "origin")
	if hasCommit(c.Dir, j.SHA) {
		return c.Dir, nil
	}
	if o, err := git(c.Dir, "fetch", "-q", "origin", j.SHA); err == nil && hasCommit(c.Dir, j.SHA) {
		return c.Dir, nil
	} else if o != "" {
		out = o
	}
	return "", fmt.Errorf("%s isn't on origin or in %s: %s", short(j.SHA), j.Dir, strings.TrimSpace(out))
}

// adopt onboards each repo that has runs from before #114 and a local CI_MODE. Its clone copies
// objects from the newest run's folder that's still a repository.
func (q *Queue) adopt() {
	seen := map[string]bool{}
	from := map[string]string{}
	var order []string
	for _, j := range q.Jobs() {
		if !seen[j.Repo] {
			seen[j.Repo] = true
			order = append(order, j.Repo)
		}
		if _, ok := q.cloneOf(j.Repo); ok {
			continue
		}
		if from[j.Repo] == "" && gitDir(j.Dir) != "" {
			from[j.Repo] = j.Dir
		}
	}
	for _, repo := range order {
		if _, ok := q.cloneOf(repo); ok {
			continue
		}
		if mode, err := q.mode(repo); err != nil || mode != "local" {
			continue
		}
		if _, err := q.Onboard(repo, from[repo]); err != nil {
			log.Printf("local-ci serve: couldn't onboard %s: %v", repo, err)
		}
	}
}

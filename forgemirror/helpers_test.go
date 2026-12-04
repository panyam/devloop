package forgemirror

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// TestMain gives git an identity, since CI has no git config.
func TestMain(m *testing.M) {
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t",
		"GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@t"} {
		os.Setenv(k, v)
	}
	os.Exit(m.Run())
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v in %s: %v: %s", args, dir, err, errb.String())
	}
	return strings.TrimSpace(out.String())
}

// upstream is a repo on the fake GitHub: a bare repo plus a work clone that
// commits and pushes to it.
type upstream struct {
	t          *testing.T
	bare, work string
}

func newUpstream(t *testing.T, root, owner, name string) *upstream {
	t.Helper()
	u := &upstream{t: t, bare: filepath.Join(root, "github", owner, name+".git"), work: filepath.Join(root, "work", owner, name)}
	for _, d := range []string{u.bare, u.work} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run(t, u.bare, "init", "-q", "--bare", "-b", "main")
	run(t, u.work, "init", "-q", "-b", "main")
	run(t, u.work, "remote", "add", "origin", u.bare)
	return u
}

// commit makes an empty commit on the work clone's current branch and
// returns its sha. It does not push.
func (u *upstream) commit(msg string) string {
	run(u.t, u.work, "commit", "-q", "--allow-empty", "-m", msg)
	return run(u.t, u.work, "rev-parse", "HEAD")
}

func (u *upstream) push(args ...string) {
	run(u.t, u.work, append([]string{"push", "-q", "-f", "origin"}, args...)...)
}

// fakeSource is GitHub for tests: repos it lists, and lookups for repos
// it does not list (renamed or deleted).
type fakeSource struct {
	root    string
	repos   []SourceRepo
	renamed map[string]string
}

func (s *fakeSource) List(owner string) ([]SourceRepo, error) {
	var out []SourceRepo
	for _, r := range s.repos {
		if r.Owner == owner {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *fakeSource) Lookup(full string) (string, error) {
	if now, ok := s.renamed[full]; ok {
		return now, nil
	}
	for _, r := range s.repos {
		if r.FullName() == full {
			return full, nil
		}
	}
	return "", ErrNotFound
}

func (s *fakeSource) URL(owner, name string) string {
	return filepath.Join(s.root, "github", owner, name+".git")
}

// fakeForge keeps mirrors as bare repos under dir, so pushes are real.
type fakeForge struct {
	dir string

	mu      sync.Mutex
	private map[string]bool
	calls   []string
}

func newFakeForge(t *testing.T, dir string) *fakeForge {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return &fakeForge{dir: dir, private: map[string]bool{}}
}

func (f *fakeForge) path(owner, name string) string { return filepath.Join(f.dir, owner, name+".git") }

func (f *fakeForge) record(format string, args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fmt.Sprintf(format, args...))
}

func (f *fakeForge) called(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func (f *fakeForge) Get(owner, name string) (Mirror, error) {
	if _, err := os.Stat(f.path(owner, name)); err != nil {
		return Mirror{}, ErrNotFound
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return Mirror{Private: f.private[owner+"/"+name]}, nil
}

func (f *fakeForge) Create(owner, name string, private bool, desc, website string) error {
	f.record("create %s/%s", owner, name)
	p := f.path(owner, name)
	if err := os.MkdirAll(p, 0o755); err != nil {
		return err
	}
	if out, err := exec.Command("git", "-C", p, "init", "-q", "--bare").CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, out)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.private[owner+"/"+name] = private
	return nil
}

func (f *fakeForge) SetPrivate(owner, name string, private bool) error {
	f.record("visibility %s/%s %v", owner, name, private)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.private[owner+"/"+name] = private
	return nil
}

func (f *fakeForge) Unprotect(owner, name string) error {
	f.record("unprotect %s/%s", owner, name)
	return nil
}

func (f *fakeForge) Delete(owner, name string) error {
	f.record("delete %s/%s", owner, name)
	return os.RemoveAll(f.path(owner, name))
}

// fixture is a Runner wired to a fake GitHub and two fake forges: "lab"
// takes every repo, "berg" takes public ones only.
type fixture struct {
	root      string
	src       *fakeSource
	lab, berg *fakeForge
	r         *Runner
	out       *bytes.Buffer
	notes     []string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	fx := &fixture{root: root, src: &fakeSource{root: root, renamed: map[string]string{}}, out: &bytes.Buffer{}}
	fx.lab = newFakeForge(t, filepath.Join(root, "lab"))
	fx.berg = newFakeForge(t, filepath.Join(root, "berg"))
	cfg := &Config{Owners: []string{"acme"}, Cache: filepath.Join(root, "cache"), Targets: []*Target{
		{Name: "lab", Forge: "gitlab", Host: "lab.test", User: "acme", GitURL: fx.lab.dir},
		{Name: "berg", Forge: "forgejo", Host: "berg.test", User: "acme", PublicOnly: true, GitURL: fx.berg.dir},
	}}
	if err := cfg.check(); err != nil {
		t.Fatal(err)
	}
	st, err := OpenState(cfg.Cache)
	if err != nil {
		t.Fatal(err)
	}
	fx.r = &Runner{Config: cfg, Source: fx.src, State: st, Out: fx.out,
		Forges: map[string]Forge{"lab": fx.lab, "berg": fx.berg},
		Notify: func(m string) { fx.notes = append(fx.notes, m) }}
	return fx
}

// repo adds owner/name to the fake GitHub with one commit on main.
func (fx *fixture) repo(t *testing.T, name string, private bool) *upstream {
	u := newUpstream(t, fx.root, "acme", name)
	u.commit("first")
	u.push("main")
	fx.src.repos = append(fx.src.repos, SourceRepo{Owner: "acme", Name: name, Private: private})
	return u
}

func (fx *fixture) sync(t *testing.T, opts Options) Summary {
	t.Helper()
	sum, err := fx.r.Sync(opts)
	if err != nil {
		t.Fatal(err)
	}
	return sum
}

// refs lists a bare repo's branches and tags.
func refs(t *testing.T, dir string) map[string]string {
	t.Helper()
	m, err := localRefs(dir)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func sameRefs(t *testing.T, what string, got, want map[string]string) {
	t.Helper()
	if formatRefs(got) != formatRefs(want) {
		t.Errorf("%s refs:\n%s\nwant:\n%s", what, formatRefs(got), formatRefs(want))
	}
}

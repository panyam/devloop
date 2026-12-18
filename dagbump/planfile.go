package dagbump

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/mod/semver"
	"gopkg.in/yaml.v3"
)

// DefaultPlanFile is where plan --write saves and apply reads.
const DefaultPlanFile = "dagbump.plan"

// PlanFile is the hand-off between dagbump plan, whoever writes the notes,
// and dagbump apply.
type PlanFile struct {
	Format   int      `yaml:"dagbump_plan"`
	Created  string   `yaml:"created"`
	Manifest string   `yaml:"manifest"`
	Seeds    []string `yaml:"seeds,omitempty"`
	Changed  bool     `yaml:"changed,omitempty"`
	// Vuln records plan --vuln, so --carry scans again.
	Vuln bool `yaml:"vuln,omitempty"`
	// NotScanned lists the folders plan --vuln could not scan, and why.
	NotScanned []string `yaml:"not_scanned,omitempty"`
	// NotLoaded lists the projects whose clone or .dagbump.yaml failed to
	// load, and why. The plan leaves them out, so a cascade stops short of them.
	NotLoaded []string    `yaml:"not_loaded,omitempty"`
	Units     []*PlanUnit `yaml:"units"`

	path string
}

// PlanUnit is one unit's entry. dagbump plan fills the context fields; the
// agent or person fills bump/version, notes, and optionally only and skip;
// dagbump apply fills status, released, tags and error.
type PlanUnit struct {
	Unit   string `yaml:"unit"`
	Wave   int    `yaml:"wave"`
	Action string `yaml:"action"`
	Path   string `yaml:"path"`
	Head   string `yaml:"head"`
	// Presets maps each preset file the unit's config extends to a hash of
	// its contents. apply refuses the unit when one changed.
	Presets    map[string]string `yaml:"presets,omitempty"`
	Current    string            `yaml:"current,omitempty"`
	Versioning string            `yaml:"versioning"`
	HasConfig  bool              `yaml:"has_config"`
	WaitsFor   []string          `yaml:"waits_for,omitempty"`
	Reasons    []string          `yaml:"reasons,omitempty"`
	Updates    []string          `yaml:"updates,omitempty"`
	Commits    []string          `yaml:"commits,omitempty"`
	Changed    []string          `yaml:"changed_dirs,omitempty"`
	DiffStat   string            `yaml:"diffstat,omitempty"`
	Warnings   []string          `yaml:"warnings,omitempty"`
	// Security lists the advisories this unit's update fixes (plan --vuln).
	Security []Finding `yaml:"security,omitempty"`

	Bump    string   `yaml:"bump"`
	Version string   `yaml:"version"`
	Only    []string `yaml:"only,omitempty"`
	Skip    bool     `yaml:"skip,omitempty"`
	Notes   string   `yaml:"notes"`

	Status   string   `yaml:"status"`
	Released string   `yaml:"released,omitempty"`
	Tags     []string `yaml:"tags,omitempty"`
	Error    string   `yaml:"error,omitempty"`
}

const planHeader = `# dagbump plan: written by "dagbump plan --write", run by "dagbump apply".
#
# For each unit with action: release, fill in:
#   bump: patch | minor | major     (or version: vX.Y.Z to pick the number)
#   notes: |
#     Markdown release notes. They become the tag annotation, the GitHub
#     release body, and the CHANGELOG / docs/releases entry.
# Optional per unit:
#   only: [ext/auth]   tag just these modules (and the unit's modules that require them)
#   skip: true         leave the unit out of this run
# Leave the other fields alone. apply refuses a unit whose repo has new
# commits since "head", since its notes would describe the wrong change set.
# "dagbump plan --write --carry <old plan>" rewrites the plan and keeps the
# filled fields of units that have not moved on.
# "dagbump notes --agent '<cmd>'" can fill bump and notes by running an agent per unit.

`

// NewPlanFile builds a plan file from a computed plan.
func (g *Graph) NewPlanFile(plan *Plan, seeds []string, changed bool) (*PlanFile, error) {
	pf := &PlanFile{Format: 1, Created: time.Now().UTC().Format(time.RFC3339), Manifest: CompactPath(g.Manifest.Path()),
		Seeds: seeds, Changed: changed}
	for _, p := range g.NotLoaded() {
		pf.NotLoaded = append(pf.NotLoaded, p.Name+": "+p.LoadErr.Error())
	}
	inPlan := map[*Unit]bool{}
	for _, n := range plan.Nodes {
		inPlan[n.Unit] = !n.Held
	}
	for _, n := range plan.Nodes {
		u, p := n.Unit, n.Unit.Project
		pu := &PlanUnit{Unit: u.Name, Wave: n.Wave, Action: n.Action, Path: CompactPath(p.Dir), Current: u.Version,
			Versioning: map[bool]string{true: "lockstep", false: "changed"}[u.Lockstep()], HasConfig: p.HasConfig,
			Reasons: n.Reasons, Warnings: p.Warnings, Security: n.Security, Status: "pending"}
		head, err := headOf(p)
		if err != nil {
			return nil, err
		}
		pu.Head = head
		pu.Presets = presetHashes(p)
		if w := provenanceWarning(u); w != "" {
			pu.Warnings = append(append([]string{}, pu.Warnings...), w)
		}
		if f := g.Manifest.Frozen(u.Name, p.Name, time.Now()); f != nil {
			pu.Warnings = append(append([]string{}, pu.Warnings...), strings.TrimSpace(fmt.Sprintf("frozen until %s %s", f.Until, f.Reason)))
		}
		waits := map[string]bool{}
		for _, e := range g.Deps[u] {
			if inPlan[e.To] && e.To != u {
				waits[e.To.Name] = true
			}
		}
		pu.WaitsFor = sortedKeys(waits)
		for _, e := range n.Updates {
			to := e.Latest
			if !e.Lagging {
				to = e.To.Name + "'s new release"
			}
			pu.Updates = append(pu.Updates, fmt.Sprintf("%s: %s %s -> %s", depFile(e), e.Module, e.Required, to))
		}
		if n.Action == "release" {
			c, err := g.Context(u)
			if err != nil {
				return nil, err
			}
			for _, cm := range c.Commits {
				pu.Commits = append(pu.Commits, cm.Hash+" "+cm.Subject)
			}
			pu.Changed, pu.DiffStat = c.ChangedDirs, c.DiffStat
		}
		if n.Action == "none" {
			pu.Status = "done"
		}
		pu.Skip = n.Held
		pf.Units = append(pf.Units, pu)
	}
	return pf, nil
}

func presetHashes(p *Project) map[string]string {
	if p.Config == nil || len(p.Config.Presets()) == 0 {
		return nil
	}
	out := map[string]string{}
	for _, ps := range p.Config.Presets() {
		out[CompactPath(ps.Path)] = ps.Hash
	}
	return out
}

func headOf(p *Project) (string, error) {
	return git(p.Dir, "rev-parse", "--short=12", p.branchRef())
}

// LoadPlanFile reads a plan file.
func LoadPlanFile(path string) (*PlanFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	pf := &PlanFile{path: path}
	if err := yaml.Unmarshal(data, pf); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if pf.Format != 1 {
		return nil, fmt.Errorf("%s: not a dagbump plan (dagbump_plan: %d)", path, pf.Format)
	}
	return pf, nil
}

// Save writes the plan file to path (or where it was loaded from).
func (pf *PlanFile) Save(path string) error {
	if path != "" {
		pf.path = path
	}
	var buf bytes.Buffer
	buf.WriteString(planHeader)
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(pf); err != nil {
		return err
	}
	return os.WriteFile(pf.path, buf.Bytes(), 0o644)
}

// Path is where the plan file lives.
func (pf *PlanFile) Path() string { return pf.path }

// Unfilled counts the release units that still need a bump (or version) or
// notes: the work left before apply runs. Skipped and done units don't count.
func (pf *PlanFile) Unfilled() int {
	n := 0
	for _, pu := range pf.Units {
		if pu.Skip || pu.Action != "release" || pu.Status == "done" {
			continue
		}
		if (pu.Bump == "" && pu.Version == "") || pu.Notes == "" {
			n++
		}
	}
	return n
}

// Resolve checks the filled-in fields and works out each release's version.
// It returns one line per problem.
func (pf *PlanFile) Resolve(allowEmptyNotes bool) []string {
	var problems []string
	for _, pu := range pf.Units {
		if pu.Skip || pu.Action != "release" || pu.Status == "done" {
			continue
		}
		v := pu.Version
		switch {
		case v != "":
			if !strings.HasPrefix(v, "v") {
				v = "v" + v
			}
			if !semver.IsValid(v) {
				problems = append(problems, fmt.Sprintf("%s: version %q is not semver", pu.Unit, pu.Version))
				continue
			}
			if pu.Current != "" && semver.Compare(v, pu.Current) <= 0 {
				problems = append(problems, fmt.Sprintf("%s: version %s is not above %s", pu.Unit, v, pu.Current))
				continue
			}
			if pu.Bump != "" && pu.Current != "" {
				if want, err := NextVersion(pu.Current, pu.Bump); err == nil && want != v {
					problems = append(problems, fmt.Sprintf("%s: bump %s gives %s, but version says %s; clear one", pu.Unit, pu.Bump, want, v))
					continue
				}
			}
		case pu.Bump != "":
			if pu.Current == "" {
				problems = append(problems, fmt.Sprintf("%s: no release yet, so give version, not bump", pu.Unit))
				continue
			}
			var err error
			if v, err = NextVersion(pu.Current, pu.Bump); err != nil {
				problems = append(problems, fmt.Sprintf("%s: %v", pu.Unit, err))
				continue
			}
		default:
			problems = append(problems, fmt.Sprintf("%s: needs bump or version", pu.Unit))
			continue
		}
		pu.Version = v
		if strings.TrimSpace(pu.Notes) == "" && !allowEmptyNotes {
			problems = append(problems, fmt.Sprintf("%s: needs notes", pu.Unit))
		}
	}
	return problems
}

// ApplyOptions controls Apply.
type ApplyOptions struct {
	DryRun bool
	Wait   time.Duration
	// ProxyWait is passed to each release; see ReleaseOptions.
	ProxyWait time.Duration
	// CheckLevel is passed to each update; see UpdateOptions.
	CheckLevel string
	// PR runs every unit in PR mode; see PROptions. Repos with pr: in
	// their .dagbump.yaml use it either way.
	PR  *PROptions
	Out io.Writer
	// MaxReleases stops the run before its next release once this many
	// units released; 0 means no limit. A rerun goes on from there.
	MaxReleases int
	// IgnoreWindow runs outside the manifest's release windows. It does
	// not lift a freeze.
	IgnoreWindow bool
	// Now is the clock for windows and freezes; nil means time.Now.
	Now func() time.Time
	// OTP is passed to each release; see ReleaseOptions.
	OTP string
	// InPlace runs each unit in the clone itself, as before issue 143,
	// rather than in a clean worktree of origin's default branch beside it.
	InPlace bool
}

// Apply runs the plan file unit by unit in wave order: dependency updates,
// then the release. It reloads the graph before each unit, so each one sees
// the tags the earlier ones pushed, and it saves progress to the plan file
// after each unit, so a rerun picks up where a failure stopped.
// usePlanPaths points each project at the clone the plan was written from,
// when that differs from the manifest's. dagbump dev off --release writes a
// plan from a worktree, and the plan's heads are that worktree's heads. It
// returns a note per project it moved.
func (pf *PlanFile) usePlanPaths(m *Manifest) []string {
	var notes []string
	done := map[string]bool{}
	for _, pu := range pf.Units {
		project, _, _ := strings.Cut(pu.Unit, "/")
		spec := m.Find(project)
		if done[project] || spec == nil || pu.Path == "" {
			continue
		}
		done[project] = true
		if ExpandPath(pu.Path) != ExpandPath(spec.Path) {
			notes = append(notes, fmt.Sprintf("%s: using %s, the clone the plan was written from, not the manifest's %s", project, pu.Path, spec.Path))
			spec.Path = pu.Path
		}
	}
	return notes
}

func Apply(m *Manifest, pf *PlanFile, opts ApplyOptions) error {
	if problems := pf.Resolve(false); len(problems) > 0 {
		return fmt.Errorf("the plan is not ready:\n  %s", strings.Join(problems, "\n  "))
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	released := 0
	save := func() error {
		if opts.DryRun {
			return nil
		}
		return pf.Save("")
	}
	for _, note := range pf.usePlanPaths(m) {
		fmt.Fprintf(opts.Out, "# %s\n", note)
	}
	if err := checkPlanNpmLogin(m, pf, opts); err != nil {
		return err
	}
	// failed holds each unit that failed or waits on one, with the unit that
	// failed. A failure stops only the units that wait on it.
	failed := map[string]string{}
	var failures []error
	for _, pu := range pf.Units {
		if pu.Skip || pu.Status == "done" || pu.Action == "none" {
			continue
		}
		if cause := blockedBy(pu, failed); cause != "" {
			failed[pu.Unit] = cause
			pu.Error = "waits for " + cause + ", which failed"
			fmt.Fprintf(opts.Out, "\n== wave %d: skip %s: it %s\n", pu.Wave, pu.Unit, pu.Error)
			if err := save(); err != nil {
				return err
			}
			continue
		}
		if pu.Action == "release" && opts.MaxReleases > 0 && released >= opts.MaxReleases {
			fmt.Fprintf(opts.Out, "\nstopped after %s (--max-releases); rerun apply to go on\n", plural(released, "release", "releases"))
			return nil
		}
		project, _, _ := strings.Cut(pu.Unit, "/")
		if err := m.Gate(pu.Unit, project, now(), opts.IgnoreWindow); err != nil {
			if !opts.DryRun {
				return err
			}
			fmt.Fprintf(opts.Out, "\n# a real run stops here: %v\n", err)
		}
		fmt.Fprintf(opts.Out, "\n== wave %d: %s %s\n", pu.Wave, pu.Action, pu.Unit)
		err := applyUnit(m, pu, opts, save)
		if err != nil {
			pu.Status, pu.Error = "failed", err.Error()
			if serr := save(); serr != nil {
				return errors.Join(err, serr)
			}
			failed[pu.Unit] = pu.Unit
			failures = append(failures, fmt.Errorf("%s: %w", pu.Unit, err))
			fmt.Fprintf(opts.Out, "  # %s failed; going on with the units that don't wait on it\n", pu.Unit)
			continue
		}
		pu.Error = ""
		if err := save(); err != nil {
			return err
		}
		if pu.Action == "release" {
			released++
		}
	}
	if opts.DryRun {
		fmt.Fprintln(opts.Out, "\n# dry run: later waves show their updates against today's tags, since nothing upstream was released")
	}
	return applyFailures(failures, failed)
}

// blockedBy names the failed unit pu waits on, directly or through another
// blocked unit, or returns "".
func blockedBy(pu *PlanUnit, failed map[string]string) string {
	for _, w := range pu.WaitsFor {
		if cause, ok := failed[w]; ok {
			return cause
		}
	}
	return ""
}

// applyFailures reports every unit that failed, and how many units each
// failure held back, as one error.
func applyFailures(failures []error, failed map[string]string) error {
	if len(failures) == 0 {
		return nil
	}
	held := map[string]int{}
	for unit, cause := range failed {
		if unit != cause {
			held[cause]++
		}
	}
	var lines []string
	for _, err := range failures {
		line := err.Error()
		unit, _, _ := strings.Cut(line, ":")
		if n := held[unit]; n > 0 {
			line += fmt.Sprintf(" (held back %s)", plural(n, "unit", "units"))
		}
		lines = append(lines, line)
	}
	if len(lines) == 1 {
		return errors.New(lines[0])
	}
	return fmt.Errorf("%d units failed:\n  %s", len(lines), strings.Join(lines, "\n  "))
}

// applyUnit runs the unit in a clean worktree of its project (see
// applytree.go), unless the run is a dry run or opts.InPlace is set. A
// failed unit keeps its worktree, and a rerun goes on there.
func applyUnit(m *Manifest, pu *PlanUnit, opts ApplyOptions, save func() error) error {
	project, _, _ := strings.Cut(pu.Unit, "/")
	spec := m.Find(project)
	if opts.DryRun || opts.InPlace || spec == nil {
		return applyUnitIn(m, pu, opts, save)
	}
	clone := ExpandPath(spec.Path)
	fresh := pu.Status == "" || pu.Status == "pending"
	tree, err := openApplyTree(clone, project, fresh, opts.Out)
	if err != nil {
		return err
	}
	if fresh {
		def := defaultBranch(clone)
		if _, err := git(clone, "merge-base", "--is-ancestor", pu.Head, "origin/"+def); err != nil {
			return fmt.Errorf("the plan saw %s at %s, and origin/%s doesn't have it; apply releases from origin, so push %s, then rerun dagbump plan --write --carry <this plan>",
				project, pu.Head, def, CompactPath(clone))
		}
	}
	path, detachedAs, ahead := spec.Path, spec.DetachedAs, spec.DetachedAhead
	spec.Path, spec.DetachedAs, spec.DetachedAhead = tree, defaultBranch(clone), true
	err = applyUnitIn(m, pu, opts, save)
	spec.Path, spec.DetachedAs, spec.DetachedAhead = path, detachedAs, ahead
	if err != nil {
		return fmt.Errorf("%w (kept %s for a look; a rerun goes on there)", err, CompactPath(tree))
	}
	closeApplyTree(clone, tree, opts.Out)
	return nil
}

func applyUnitIn(m *Manifest, pu *PlanUnit, opts ApplyOptions, save func() error) error {
	r := &Runner{DryRun: opts.DryRun, Out: opts.Out}
	g, err := BuildGraph(m)
	if err != nil {
		return err
	}
	u, err := g.Get(pu.Unit)
	if err != nil {
		return err
	}
	p := u.Project
	if err := Preflight(p, false); err != nil {
		return err
	}
	if rp := unpushedRelease(u, pu); rp != nil {
		fmt.Fprintf(opts.Out, "  # %s %s is committed and tagged here but not on origin; pushing it, then resuming its release\n", u.Name, pu.Version)
		if err := pushTags(p, r, rp.Tags); err != nil {
			return err
		}
		if !opts.DryRun {
			if err := fetchTags(p.Dir); err != nil {
				return err
			}
		}
	}
	if resumable(u, pu) {
		fmt.Fprintf(opts.Out, "  # %s %s is on origin; resuming its release\n", u.Name, pu.Version)
		rp, err := g.Resume(u, r, ReleaseOptions{Version: pu.Version, ProxyWait: opts.ProxyWait, OTP: opts.OTP})
		if err != nil {
			return err
		}
		if !opts.DryRun {
			pu.Status, pu.Released, pu.Tags = "done", rp.Version, rp.Tags
		}
		return nil
	}
	head, err := headOf(p)
	if err != nil {
		return err
	}
	if head != pu.Head {
		return fmt.Errorf("%s moved from %s to %s since the plan; rerun dagbump plan --write --carry <this plan> and check its notes", p.Name, pu.Head, head)
	}
	now := presetHashes(p)
	for _, path := range sortedKeys(unionKeys(pu.Presets, now)) {
		if pu.Presets[path] != now[path] {
			return fmt.Errorf("preset %s changed since the plan; rerun dagbump plan --write --carry <this plan> and check its notes", path)
		}
	}
	if !opts.DryRun {
		if err := fetchTags(p.Dir); err != nil {
			return err
		}
		if n, err := git(p.Dir, "rev-list", "--count", "HEAD..origin/"+p.DefaultBranch); err == nil && n != "0" {
			return fmt.Errorf("origin/%s of %s has %s commit(s) the plan has not seen; pull, rerun dagbump plan --write --carry <this plan> and check its notes", p.DefaultBranch, p.Name, n)
		}
	}
	g.FetchTags(u)
	if g, err = BuildGraph(m); err != nil {
		return err
	}
	u, _ = g.Get(pu.Unit)
	if pu.Action == "release" && pu.Released == "" && u.Version != pu.Current {
		return fmt.Errorf("%s's current version moved from %s to %s since the plan; rerun dagbump plan --write --carry <this plan> and check its notes",
			u.Name, dashIfEmpty(pu.Current), dashIfEmpty(u.Version))
	}

	if pu.Status == "pending" || pu.Status == "failed" && pu.Released == "" {
		if _, err := g.Update(u, r, UpdateOptions{Push: pu.Action == "update", Wait: opts.Wait, CheckLevel: opts.CheckLevel, Security: pu.Security, PR: opts.PR}); err != nil {
			return err
		}
		// In PR mode the update commit is not on origin until the release
		// PR merges, and a stop resets it away, so a rerun redoes it.
		if !opts.DryRun && (pu.Action == "update" || prOptionsFor(p, opts.PR) == nil) {
			if pu.Head, err = headOf(p); err != nil {
				return err
			}
			pu.Status = "updated"
			if err := save(); err != nil {
				return err
			}
		}
	}
	if pu.Action == "update" {
		pu.Status = "done"
		return nil
	}

	if g, err = BuildGraph(m); err != nil {
		return err
	}
	u, _ = g.Get(pu.Unit)
	if len(u.Unreleased) == 0 && len(g.LaggingDeps(u, true)) == 0 && !opts.DryRun {
		fmt.Fprintf(opts.Out, "  # %s has nothing to release (an upstream release was skipped?); marking done\n", u.Name)
		pu.Status = "done"
		return nil
	}
	notesFile, err := os.CreateTemp("", "dagbump-notes-*.md")
	if err != nil {
		return err
	}
	defer os.Remove(notesFile.Name())
	if _, err := notesFile.WriteString(strings.TrimSpace(pu.Notes) + "\n"); err != nil {
		return err
	}
	notesFile.Close()
	rp, err := g.Release(u, r, ReleaseOptions{Version: pu.Version, Notes: notesFile.Name(), Only: pu.Only,
		AllowLagging: opts.DryRun, Force: opts.DryRun, ProxyWait: opts.ProxyWait, PR: opts.PR, OTP: opts.OTP})
	if err != nil {
		return err
	}
	if !opts.DryRun {
		pu.Status, pu.Released, pu.Tags = "done", rp.Version, rp.Tags
	}
	return nil
}

// resumable reports whether a failed release unit already pushed its tag,
// so apply finishes it with Resume instead of refusing the moved repo.
func resumable(u *Unit, pu *PlanUnit) bool {
	if pu.Action != "release" || pu.Status != "failed" || pu.Version == "" {
		return false
	}
	rp, err := resumePlan(u, pu.Version)
	if err != nil {
		return false
	}
	out, err := git(u.Project.Dir, "ls-remote", "--tags", "origin", "refs/tags/"+rp.Tags[0])
	return err == nil && out != ""
}

// unpushedRelease returns the release of a failed unit that stopped at its
// push: the unit's version tag is here and not on origin, HEAD is the tagged
// release commit or the commit restoring in-repo replaces after it, and the
// tag sits on top of origin's default branch. A pre-push hook refusing the
// push leaves this state. It returns nil otherwise.
func unpushedRelease(u *Unit, pu *PlanUnit) *ReleasePlan {
	if pu.Action != "release" || pu.Status != "failed" || pu.Version == "" {
		return nil
	}
	rp, err := resumePlan(u, pu.Version)
	if err != nil {
		return nil
	}
	p, tag := u.Project, rp.Tags[0]
	if out, err := git(p.Dir, "ls-remote", "--tags", "origin", "refs/tags/"+tag); err != nil || out != "" {
		return nil
	}
	if _, err := git(p.Dir, "merge-base", "--is-ancestor", tag, "HEAD"); err != nil {
		return nil
	}
	after, err := git(p.Dir, "log", "--format=%s", tag+"..HEAD")
	if err != nil {
		return nil
	}
	for _, subject := range strings.Split(after, "\n") {
		if subject != "" && subject != "release: restore in-repo replaces after "+pu.Version {
			return nil
		}
	}
	if _, err := git(p.Dir, "fetch", "--quiet", "origin", p.DefaultBranch); err != nil {
		return nil
	}
	if _, err := git(p.Dir, "merge-base", "--is-ancestor", "origin/"+p.DefaultBranch, tag); err != nil {
		return nil
	}
	return rp
}

// checkPlanNpmLogin checks the npm login for every release in the plan
// that publishes to npm itself, before the first unit runs, so a missing
// login stops apply before any tag goes out (issue 77).
func checkPlanNpmLogin(m *Manifest, pf *PlanFile, opts ApplyOptions) error {
	g, err := BuildGraph(m)
	if err != nil {
		return err
	}
	r := &Runner{DryRun: opts.DryRun, Out: opts.Out}
	for _, pu := range pf.Units {
		if pu.Skip || pu.Status == "done" || pu.Action != "release" {
			continue
		}
		u, err := g.Get(pu.Unit)
		if err != nil || u.NpmPublish() != "direct" || len(u.PublicNpm()) == 0 {
			continue
		}
		if err := checkNpmLogin(u.Project, r, u.PublicNpm()); err != nil {
			return err
		}
	}
	return nil
}

// NotesOptions controls FillNotes.
type NotesOptions struct {
	Agent string // shell command; reads the prompt on stdin, prints front matter + notes
	Jobs  int
	Force bool // redo units that already have notes
	Out   io.Writer
}

const notesPrompt = `Write release notes for %s, which goes from %s to its next version.
The JSON below describes the release: the commits since %s, the changed folders,
the dependency updates it carries, and the plan's other units with their versions.
Read diffs with "git show <hash>" in %s where a subject does not explain the change.

Pick the bump:
- major: a breaking change to a public API, at 1.0 or later
- minor: new API or behaviour; also a breaking change before 1.0
- patch: fixes, docs, internal changes, or a release that only moves dependencies
- minor at least when counted_commits is more than %d, even if every change is a
  fix; say so in the opening paragraph. counted_commits leaves out dependency
  bumps and docs: and chore: commits.

Reply with front matter, then the notes in markdown, and nothing else:

---
bump: minor
---
One short paragraph on why this release exists.

Then sections as needed: Breaking, Added, Changed, Fixed, Dependencies. One line
per change, grouped by theme. Breaking items say what to change. Write plain
GitHub refs (PR 813, issue 818). No headings above the sections.

When the JSON has security_fixes, the release exists for them: say so in the
opening paragraph, and put a Security section first, one line per advisory ID
with the module and the fixed version.

%s
`

// FillNotes runs the agent once per release unit that has no notes, wave by
// wave, up to Jobs at a time within a wave. The agent gets the prompt on
// stdin and DAGBUMP_CONTEXT pointing at the same JSON. Its reply may start
// with front matter (bump: / version:), and the rest is the notes.
func FillNotes(pf *PlanFile, opts NotesOptions) error {
	if opts.Jobs < 1 {
		opts.Jobs = 1
	}
	maxWave := 0
	for _, pu := range pf.Units {
		if pu.Wave > maxWave {
			maxWave = pu.Wave
		}
	}
	var mu sync.Mutex
	for wave := 1; wave <= maxWave; wave++ {
		versions := pf.plannedVersions()
		var todo []*PlanUnit
		for _, pu := range pf.Units {
			if pu.Wave == wave && pu.Action == "release" && !pu.Skip && pu.Status != "done" &&
				(opts.Force || strings.TrimSpace(pu.Notes) == "") {
				todo = append(todo, pu)
			}
		}
		sem := make(chan struct{}, opts.Jobs)
		var wg sync.WaitGroup
		var firstErr error
		for _, pu := range todo {
			wg.Add(1)
			go func(pu *PlanUnit) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				prompt, data := pf.unitPrompt(pu, versions)
				reply, err := runNotesAgent(opts.Agent, pu, prompt, data)
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					fmt.Fprintf(opts.Out, "  %s: %v\n", pu.Unit, err)
					if firstErr == nil {
						firstErr = fmt.Errorf("%s: %w", pu.Unit, err)
					}
					return
				}
				applyNotesReply(pu, reply, opts.Force)
				fmt.Fprintf(opts.Out, "  %s: bump %s, %d lines of notes\n", pu.Unit, dashIfEmpty(pu.Bump+pu.Version), strings.Count(pu.Notes, "\n")+1)
				if err := pf.Save(""); err != nil && firstErr == nil {
					firstErr = err
				}
			}(pu)
		}
		wg.Wait()
		if firstErr != nil {
			return firstErr
		}
	}
	return nil
}

// minorAfterCommits is the commit count above which the notes prompt asks
// for at least a minor bump.
const minorAfterCommits = 10

// plannedVersions maps each unit that is not skipped to the version its bump
// or version gives, for units that have one.
func (pf *PlanFile) plannedVersions() map[string]string {
	out := map[string]string{}
	for _, pu := range pf.Units {
		if pu.Skip {
			continue
		}
		v := pu.Version
		if v == "" && pu.Bump != "" && pu.Current != "" {
			v, _ = NextVersion(pu.Current, pu.Bump)
		}
		if v != "" {
			out[pu.Unit] = v
		}
	}
	return out
}

// countedCommits counts the commits that weigh on the bump: all but
// dependency bumps and docs: and chore: commits.
func countedCommits(commits []string) int {
	n := 0
	for _, c := range commits {
		_, subject, _ := strings.Cut(c, " ")
		if !strings.HasPrefix(subject, "deps: bump") && !strings.HasPrefix(subject, "docs:") && !strings.HasPrefix(subject, "chore:") {
			n++
		}
	}
	return n
}

// unitPrompt builds the notes prompt and its context JSON for one unit.
func (pf *PlanFile) unitPrompt(pu *PlanUnit, versions map[string]string) (string, []byte) {
	skipped := map[string]bool{}
	for _, o := range pf.Units {
		skipped[o.Unit] = o.Skip
	}
	waits := []string{}
	for _, w := range pu.WaitsFor {
		if !skipped[w] {
			waits = append(waits, w)
		}
	}
	ctx := map[string]any{
		"unit": pu.Unit, "path": pu.Path, "current": pu.Current, "versioning": pu.Versioning,
		"commits": pu.Commits, "counted_commits": countedCommits(pu.Commits), "changed_dirs": pu.Changed, "diffstat": pu.DiffStat,
		"dependency_updates": pu.Updates, "waits_for": waits, "planned_versions": versions,
	}
	if len(pu.Security) > 0 {
		ctx["security_fixes"] = pu.Security
	}
	data, _ := json.MarshalIndent(ctx, "", "  ")
	prompt := fmt.Sprintf(notesPrompt, pu.Unit, dashIfEmpty(pu.Current), dashIfEmpty(pu.Current), ExpandPath(pu.Path),
		minorAfterCommits, "```json\n"+string(data)+"\n```")
	return prompt, data
}

// NextForNotes returns the first release unit, in wave order, that is not
// skipped or done and has no notes yet, or nil when every one has notes.
// Wave order matters: a unit's prompt lists the versions earlier waves
// planned.
func (pf *PlanFile) NextForNotes() *PlanUnit {
	var next *PlanUnit
	for _, pu := range pf.Units {
		if pu.Action == "release" && !pu.Skip && pu.Status != "done" && strings.TrimSpace(pu.Notes) == "" &&
			(next == nil || pu.Wave < next.Wave) {
			next = pu
		}
	}
	return next
}

// NotesPrompt returns the prompt and context JSON that notes --agent would
// send for the named unit, so an agent already running can write the notes
// itself. The unit must be a release that is not skipped.
func (pf *PlanFile) NotesPrompt(unit string) (string, []byte, error) {
	pu, err := pf.notesUnit(unit)
	if err != nil {
		return "", nil, err
	}
	prompt, data := pf.unitPrompt(pu, pf.plannedVersions())
	return prompt, data, nil
}

// SetNotes parses a reply in the format notes --agent reads (optional front
// matter with bump: or version:, then the notes) into the named unit and
// saves the plan file. Front matter replaces both bump and version; a reply
// without it keeps them. It changes nothing when the unit is not a pending
// release, the bump is not patch, minor or major, the version is not semver,
// or the notes are empty.
func (pf *PlanFile) SetNotes(unit, reply string) error {
	pu, err := pf.notesUnit(unit)
	if err != nil {
		return err
	}
	if pu.Status == "done" {
		return fmt.Errorf("%s is already released", unit)
	}
	next := *pu
	if strings.HasPrefix(strings.TrimSpace(reply), "---") {
		next.Bump, next.Version = "", ""
	}
	applyNotesReply(&next, reply, true)
	switch next.Bump {
	case "", "patch", "minor", "major":
	default:
		return fmt.Errorf("%s: bump %q is not patch, minor or major", unit, next.Bump)
	}
	if v := next.Version; v != "" && !semver.IsValid("v"+strings.TrimPrefix(v, "v")) {
		return fmt.Errorf("%s: version %q is not semver", unit, v)
	}
	if strings.TrimSpace(next.Notes) == "" {
		return fmt.Errorf("%s: the reply has no notes", unit)
	}
	*pu = next
	return pf.Save("")
}

func (pf *PlanFile) notesUnit(unit string) (*PlanUnit, error) {
	for _, pu := range pf.Units {
		if pu.Unit != unit {
			continue
		}
		if pu.Action != "release" || pu.Skip {
			return nil, fmt.Errorf("%s is not a release in this plan (action %s, skip %v)", unit, pu.Action, pu.Skip)
		}
		return pu, nil
	}
	return nil, fmt.Errorf("no unit %q in %s", unit, pf.path)
}

func runNotesAgent(agent string, pu *PlanUnit, prompt string, data []byte) (string, error) {
	tmp, err := os.CreateTemp("", "dagbump-context-*.json")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	tmp.Write(data)
	tmp.Close()
	dir := ExpandPath(pu.Path)
	cmd := exec.Command("sh", "-c", agent)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "DAGBUMP_CONTEXT="+tmp.Name(), "DAGBUMP_UNIT="+pu.Unit)
	cmd.Stdin = strings.NewReader(prompt)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("agent failed: %v: %s", err, strings.TrimSpace(errb.String()))
	}
	if strings.TrimSpace(out.String()) == "" {
		return "", errors.New("agent printed nothing")
	}
	return out.String(), nil
}

// applyNotesReply splits optional front matter (bump:, version:) from the
// notes. Front matter only fills fields that are empty, unless force.
func applyNotesReply(pu *PlanUnit, reply string, force bool) {
	body := strings.TrimSpace(reply)
	if strings.HasPrefix(body, "---") {
		rest := strings.TrimPrefix(body, "---")
		if i := strings.Index(rest, "\n---"); i >= 0 {
			var fm struct{ Bump, Version string }
			if yaml.Unmarshal([]byte(rest[:i]), &fm) == nil {
				if fm.Bump != "" && (pu.Bump == "" || force) && pu.Version == "" {
					pu.Bump = fm.Bump
				}
				if fm.Version != "" && (pu.Version == "" || force) {
					pu.Version = fm.Version
				}
			}
			body = strings.TrimSpace(rest[i+4:])
		}
	}
	pu.Notes = body + "\n"
}

// planPath resolves the plan file argument.
func PlanPath(arg string) string {
	if arg == "" {
		return DefaultPlanFile
	}
	if st, err := os.Stat(arg); err == nil && st.IsDir() {
		return filepath.Join(arg, DefaultPlanFile)
	}
	return arg
}

// Held lists the units this plan skipped that are still at the version it
// planned from. Pass them as PlanOptions.Hold when rewriting the plan, so a
// skip made once holds in every later plan.
func (pf *PlanFile) Held(g *Graph) map[string]bool {
	held := map[string]bool{}
	for _, pu := range pf.Units {
		if u, ok := g.byName[pu.Unit]; ok && pu.Skip && u.Version == pu.Current {
			held[pu.Unit] = true
		}
	}
	return held
}

// CarryFrom copies bump, version, notes, only and skip from old into the
// units of pf whose current version is unchanged and whose commits include
// every commit old saw. New commits since old become a warning on the unit,
// since the carried notes do not describe them. A unit whose commits old saw
// are gone (released, rebased) carries nothing. It returns one line per unit
// that had something to carry.
func (pf *PlanFile) CarryFrom(old *PlanFile, oldPath string) []string {
	prev := map[string]*PlanUnit{}
	for _, o := range old.Units {
		prev[o.Unit] = o
	}
	var msgs []string
	for _, pu := range pf.Units {
		o := prev[pu.Unit]
		if o == nil || o.Bump == "" && o.Version == "" && o.Notes == "" && len(o.Only) == 0 && !o.Skip {
			continue
		}
		if o.Current != pu.Current {
			msgs = append(msgs, fmt.Sprintf("%s: not carried: current version is %s, the old plan had %s", pu.Unit, dashIfEmpty(pu.Current), dashIfEmpty(o.Current)))
			continue
		}
		have := map[string]bool{}
		for _, c := range pu.Commits {
			have[commitHash(c)] = true
		}
		var gone []string
		for _, c := range o.Commits {
			if !have[commitHash(c)] {
				gone = append(gone, commitHash(c))
			}
		}
		if len(gone) > 0 {
			msg := fmt.Sprintf("%s: not carried: %s no longer unreleased", pu.Unit, strings.Join(gone, ", "))
			msgs = append(msgs, msg)
			pu.Warnings = append(pu.Warnings, "notes from "+oldPath+" not carried: "+strings.Join(gone, ", ")+" no longer unreleased")
			continue
		}
		pu.Bump, pu.Version, pu.Notes, pu.Only, pu.Skip = o.Bump, o.Version, o.Notes, o.Only, o.Skip
		seen := map[string]bool{}
		for _, c := range o.Commits {
			seen[commitHash(c)] = true
		}
		var added []string
		for _, c := range pu.Commits {
			if !seen[commitHash(c)] {
				added = append(added, c)
			}
		}
		if len(added) == 0 {
			msgs = append(msgs, pu.Unit+": carried")
			continue
		}
		w := fmt.Sprintf("notes carried from %s; %d new commit(s) they do not cover: %s", oldPath, len(added), strings.Join(added, "; "))
		pu.Warnings = append(pu.Warnings, w)
		msgs = append(msgs, fmt.Sprintf("%s: carried; %d new commit(s): %s", pu.Unit, len(added), strings.Join(added, "; ")))
	}
	return msgs
}

func commitHash(line string) string {
	h, _, _ := strings.Cut(line, " ")
	return h
}

func unionKeys(a, b map[string]string) map[string]bool {
	out := map[string]bool{}
	for k := range a {
		out[k] = true
	}
	for k := range b {
		out[k] = true
	}
	return out
}

// provenanceWarning says when publish.npm_provenance cannot work as set:
// npm only signs provenance from a CI run with OIDC, and with publish.npm: ci
// the workflow runs npm publish, not dagbump.
func provenanceWarning(u *Unit) string {
	if !u.Config.Publish.NpmProvenance {
		return ""
	}
	switch u.NpmPublish() {
	case "direct":
		if os.Getenv("GITHUB_ACTIONS") != "true" {
			return "npm_provenance: npm publish --provenance needs a CI run with OIDC; it fails when apply runs here"
		}
	case "ci":
		return "npm_provenance: a workflow publishes this unit; add --provenance to the workflow's npm publish"
	}
	return ""
}

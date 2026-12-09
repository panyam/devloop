package dagbump

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

// Status is what needs attention across the manifest: libraries with
// unreleased commits, units behind a dependency's latest tag, clone
// warnings, and what `plan --changed` would do about it.
type Status struct {
	Unreleased []StatusUnreleased `json:"unreleased"`
	Lagging    []StatusLagging    `json:"lagging"`
	Warnings   []StatusWarning    `json:"warnings"`
	// Releases and Waves count the release actions and the waves of the
	// plan --changed would write.
	Releases int `json:"releases"`
	Waves    int `json:"waves"`
	// Plan is that plan, one line per unit under a "wave N" line.
	Plan string `json:"plan"`
}

// StatusUnreleased is a library with commits since its latest release.
type StatusUnreleased struct {
	Unit    string   `json:"unit"`
	Version string   `json:"version"`
	Commits []Commit `json:"commits"`
}

// StatusLagging is a unit whose requirements are behind the latest tags.
// Each dep reads "<unit> <required> -> <latest>".
type StatusLagging struct {
	Unit string   `json:"unit"`
	Kind string   `json:"kind"`
	Deps []string `json:"deps"`
}

// StatusWarning is one of a project's warnings, such as uncommitted changes
// or a local replace. A project with several units reports each warning once.
type StatusWarning struct {
	Project string `json:"project"`
	Text    string `json:"text"`
}

// Status gathers the report from the loaded graph. Unreleased is sorted by
// commit count, most first; the other lists by name.
func (g *Graph) Status() (*Status, error) {
	s := &Status{Unreleased: []StatusUnreleased{}, Lagging: []StatusLagging{}, Warnings: []StatusWarning{}}
	units := append([]*Unit{}, g.Units...)
	sort.Slice(units, func(i, j int) bool { return units[i].Name < units[j].Name })
	seen := map[*Project]bool{}
	for _, u := range units {
		if u.Kind() == "lib" && len(u.Unreleased) > 0 {
			s.Unreleased = append(s.Unreleased, StatusUnreleased{Unit: u.Name, Version: u.Version, Commits: u.Unreleased})
		}
		if lag := g.LaggingDeps(u, false); len(lag) > 0 {
			l := StatusLagging{Unit: u.Name, Kind: u.Kind()}
			seenDep := map[string]bool{}
			for _, e := range lag {
				d := fmt.Sprintf("%s %s -> %s", e.To.Name, e.Required, e.Latest)
				if !seenDep[d] {
					seenDep[d] = true
					l.Deps = append(l.Deps, d)
				}
			}
			s.Lagging = append(s.Lagging, l)
		}
		if p := u.Project; !seen[p] {
			seen[p] = true
			for _, w := range p.Warnings {
				s.Warnings = append(s.Warnings, StatusWarning{Project: p.Name, Text: w})
			}
			if p.LoadErr != nil {
				s.Warnings = append(s.Warnings, StatusWarning{Project: p.Name, Text: "load error: " + p.LoadErr.Error()})
			}
		}
	}
	for _, p := range g.NotLoaded() {
		s.Warnings = append(s.Warnings, StatusWarning{Project: p.Name, Text: "load error: " + p.LoadErr.Error()})
	}
	sort.SliceStable(s.Unreleased, func(i, j int) bool { return len(s.Unreleased[i].Commits) > len(s.Unreleased[j].Commits) })

	plan, err := g.Plan(PlanOptions{Changed: true})
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	wave := 0
	for _, n := range plan.Nodes {
		if n.Wave != wave {
			wave = n.Wave
			fmt.Fprintf(&b, "wave %d\n", wave)
		}
		if n.Action == "release" {
			s.Releases++
		}
		fmt.Fprintf(&b, "  %-8s %s %s\n", n.Action, n.Unit.Name, dashIfEmpty(n.Unit.Version))
	}
	s.Waves, s.Plan = wave, b.String()
	return s, nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// next is the command that acts on the report, or "" when nothing needs a
// release.
func (s *Status) next() string {
	if s.Releases == 0 {
		return ""
	}
	return "dagbump plan --changed --write"
}

func (s *Status) headline() string {
	return fmt.Sprintf("%s unreleased commits, %s a dependency, and %s. plan --changed would release %s in %s.",
		plural(len(s.Unreleased), "library has", "libraries have"), plural(len(s.Lagging), "unit lags", "units lag"),
		plural(len(s.Warnings), "clone warning", "clone warnings"), plural(s.Releases, "unit", "units"), plural(s.Waves, "wave", "waves"))
}

func latestSubject(c []Commit) string {
	if len(c) == 0 {
		return ""
	}
	sub := c[0].Subject
	if len(sub) > 60 {
		sub = sub[:57] + "..."
	}
	return sub
}

// WriteText writes the report for a terminal.
func (s *Status) WriteText(w io.Writer) {
	fmt.Fprintln(w, s.headline())
	if len(s.Unreleased) > 0 {
		fmt.Fprintln(w, "\nUnreleased:")
		for _, u := range s.Unreleased {
			fmt.Fprintf(w, "  %-24s %-10s %4d  %s\n", u.Unit, dashIfEmpty(u.Version), len(u.Commits), latestSubject(u.Commits))
		}
	}
	if len(s.Lagging) > 0 {
		fmt.Fprintln(w, "\nLagging:")
		for _, l := range s.Lagging {
			fmt.Fprintf(w, "  %s: %s\n", l.Unit, strings.Join(l.Deps, ", "))
		}
	}
	if len(s.Warnings) > 0 {
		fmt.Fprintln(w, "\nWarnings:")
		for _, x := range s.Warnings {
			fmt.Fprintf(w, "  %s: %s\n", x.Project, x.Text)
		}
	}
	if s.Plan != "" {
		fmt.Fprintf(w, "\nplan --changed:\n%s", s.Plan)
	}
	if n := s.next(); n != "" {
		fmt.Fprintf(w, "\nNext: %s\n", n)
	}
}

// WriteMarkdown writes the report as GitHub markdown, for an issue or a
// comment. The plan goes in a collapsed details block.
func (s *Status) WriteMarkdown(w io.Writer) {
	fmt.Fprintln(w, s.headline())
	if n := s.next(); n != "" {
		fmt.Fprintf(w, "\nNext: `%s`\n", n)
	}
	if len(s.Unreleased) > 0 {
		fmt.Fprint(w, "\n### Unreleased\n\n| unit | version | commits | latest |\n|---|---|---|---|\n")
		for _, u := range s.Unreleased {
			fmt.Fprintf(w, "| %s | %s | %d | %s |\n", u.Unit, dashIfEmpty(u.Version), len(u.Commits), mdCell(latestSubject(u.Commits)))
		}
	}
	if len(s.Lagging) > 0 {
		fmt.Fprint(w, "\n### Lagging\n\n| unit | behind |\n|---|---|\n")
		for _, l := range s.Lagging {
			fmt.Fprintf(w, "| %s | %s |\n", l.Unit, mdCell(strings.Join(l.Deps, ", ")))
		}
	}
	if len(s.Warnings) > 0 {
		fmt.Fprint(w, "\n### Warnings\n\n")
		for _, x := range s.Warnings {
			fmt.Fprintf(w, "- %s: %s\n", x.Project, x.Text)
		}
	}
	if s.Plan != "" {
		fmt.Fprintf(w, "\n<details><summary>plan --changed</summary>\n\n```\n%s```\n\n</details>\n", s.Plan)
	}
}

func mdCell(s string) string { return strings.ReplaceAll(s, "|", `\|`) }

// FetchAll fetches origin's branches and tags into every clone in m, so a
// report or plan sees releases made elsewhere and commits not yet pulled. It
// moves no working tree. It returns the fetch errors by project name.
func FetchAll(m *Manifest) map[string]error {
	errs := map[string]error{}
	for _, spec := range m.Projects {
		if spec.Skip {
			continue
		}
		if err := fetchTags(ExpandPath(spec.Path)); err != nil {
			errs[spec.Name] = err
		}
	}
	return errs
}

// BuildGraphFetched runs FetchAll and then BuildGraph, so each unit's
// version is origin's latest tag (issue 85). A clone that fails to fetch
// gets a warning, since its versions come from its local tags.
func BuildGraphFetched(m *Manifest) (*Graph, error) {
	errs := FetchAll(m)
	g, err := BuildGraph(m)
	if err != nil {
		return nil, err
	}
	for _, p := range g.Projects {
		if err := errs[p.Name]; err != nil {
			p.Warnings = append(p.Warnings, fmt.Sprintf("fetch failed, so versions come from the local tags: %v", err))
		}
	}
	return g, nil
}

// StatusIssueTitle is the title PostStatus looks for, and gives the issue it
// creates, when the target names no issue number.
const StatusIssueTitle = "dagbump status"

// PostStatus writes body as the body of a GitHub issue, so one pinned issue
// shows the latest report. target is "owner/repo#N" for a given issue, or
// "owner/repo" to reuse the open issue titled StatusIssueTitle, creating
// and pinning it when there is none. It returns the issue number, or "" for
// an issue a dry run would create.
func PostStatus(target, body string, r *Runner) (string, error) {
	repo, num, _ := strings.Cut(target, "#")
	if strings.Count(repo, "/") != 1 || strings.HasPrefix(repo, "/") || strings.HasSuffix(repo, "/") {
		return "", fmt.Errorf("--post wants owner/repo or owner/repo#N, got %q", target)
	}
	f, err := os.CreateTemp("", "dagbump-status-*.md")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	if _, err := f.WriteString(body); err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if num == "" {
		found, err := findStatusIssue(repo)
		if err != nil {
			return "", err
		}
		num = found
	}
	if num != "" {
		return num, r.Step(".", fmt.Sprintf("gh issue edit %s -R %s --body-file %s", num, repo, shellQuote(f.Name())))
	}
	if err := r.Step(".", fmt.Sprintf("gh issue create -R %s --title %s --body-file %s", repo, shellQuote(StatusIssueTitle), shellQuote(f.Name()))); err != nil {
		return "", err
	}
	if r.DryRun {
		r.Note("then pin the new issue with gh issue pin")
		return "", nil
	}
	created, err := findStatusIssue(repo)
	if err != nil || created == "" {
		return "", fmt.Errorf("created the status issue in %s but could not find it to pin: %v", repo, err)
	}
	return created, r.Step(".", fmt.Sprintf("gh issue pin %s -R %s", created, repo))
}

// findStatusIssue returns the number of repo's open issue titled exactly
// StatusIssueTitle, or "".
func findStatusIssue(repo string) (string, error) {
	return run(".", nil, "gh", "issue", "list", "-R", repo, "--state", "open", "--search", `in:title "`+StatusIssueTitle+`"`,
		"--json", "number,title", "--jq", `[.[] | select(.title == "`+StatusIssueTitle+`")][0].number // ""`)
}

package dagbump

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var githubMerge = regexp.MustCompile(`^Merge pull request (#\d+) from `)

// changeNotes lists what landed on u's first-parent line between base and
// tip: one line per merge (a GitHub merge as "#N title"), then the direct
// commits, minus the ignored subjects and paths. It returns "" when there
// is nothing to list.
func changeNotes(u *Unit, base, tip string) (string, error) {
	p := u.Project
	log := func(kind string) ([]string, error) {
		args := []string{"log", "--first-parent", kind, "--format=%h%x00%s%x00%b%x1e", base + ".." + tip, "--"}
		args = append(args, u.Pathspec()...)
		for _, g := range p.ignorePaths {
			args = append(args, ":(top,exclude,glob)"+g)
		}
		out, err := git(p.Dir, args...)
		if err != nil {
			return nil, err
		}
		var lines []string
		for _, rec := range strings.Split(out, "\x1e") {
			hash, rest, ok := strings.Cut(strings.TrimSpace(rec), "\x00")
			if !ok {
				continue
			}
			subject, body, _ := strings.Cut(rest, "\x00")
			if p.ignoredSubject(subject) {
				continue
			}
			title, _, _ := strings.Cut(strings.TrimSpace(body), "\n")
			switch m := githubMerge.FindStringSubmatch(subject); {
			case kind == "--no-merges":
				lines = append(lines, fmt.Sprintf("- %s (%s)", subject, hash))
			case m != nil && title != "":
				lines = append(lines, fmt.Sprintf("- %s %s", m[1], title))
			case title != "":
				lines = append(lines, "- "+title)
			default:
				lines = append(lines, "- "+subject)
			}
		}
		return lines, nil
	}
	merges, err := log("--merges")
	if err != nil {
		return "", err
	}
	direct, err := log("--no-merges")
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if len(merges) > 0 {
		b.WriteString("## Merged\n\n" + strings.Join(merges, "\n") + "\n")
	}
	if len(direct) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("## Commits\n\n" + strings.Join(direct, "\n") + "\n")
	}
	return b.String(), nil
}

// writeChangeNotes writes changeNotes to a temporary file and returns its
// path, or "" when there is nothing to list.
func writeChangeNotes(u *Unit, base, tip string) (string, error) {
	text, err := changeNotes(u, base, tip)
	if err != nil || text == "" {
		return "", err
	}
	f, err := os.CreateTemp("", "dagbump-notes-*.md")
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		return "", err
	}
	return f.Name(), nil
}

func (p *Project) ignoredSubject(subject string) bool {
	for _, re := range p.ignore {
		if re.MatchString(subject) {
			return true
		}
	}
	return false
}

// changelogNotes is the notes file for the changelog: none when dagbump
// generated the notes.
func (o ReleaseOptions) changelogNotes(notes string) string {
	if o.generatedNotes {
		return ""
	}
	return notes
}

// Publish creates the forge release for a version that a tag-only release
// (NoForgeRelease) already pushed, which starts the workflows that run on
// a published release. The version is opts.Version, or the unit's latest
// tag. The notes list the PRs and commits since the unit's newest
// published release below that version. With no earlier release, or
// nothing to list, they are the tag's annotation. Then it runs publishSteps as a resume does,
// so an npm package already published and a release that already exists
// are left alone. It refuses a tag that origin lacks, and a unit whose
// publish.github_release is false.
func (g *Graph) Publish(u *Unit, r *Runner, opts ReleaseOptions) (*ReleasePlan, error) {
	p := u.Project
	if gr := u.Config.Publish.GitHubRelease; gr != nil && !*gr {
		return nil, fmt.Errorf("%s sets publish.github_release: false; there is no release to publish", u.Name)
	}
	r.Env, r.Base = g.goEnv(), p.Dir
	v := opts.Version
	if v == "" {
		v = u.Version
	}
	if v == "" {
		return nil, fmt.Errorf("%s has no version tag to publish", u.Name)
	}
	if !strings.HasPrefix(v, "v") {
		v = "v" + v
	}
	rp, err := resumePlan(u, v)
	if err != nil {
		return nil, err
	}
	tag := rp.Tags[0]
	if err := tagsOnOrigin(p, rp.Tags); err != nil {
		return nil, err
	}
	prefix := strings.TrimSuffix(strings.TrimSuffix(tag, v), "/")
	releases, err := forgeFor(p).Releases(p, prefix)
	if err != nil {
		return nil, err
	}
	prev := releaseBefore(releases, prefix, v)
	fmt.Fprintf(r.Out, "publish %s %s (previous release: %s)\n", u.Name, tag, dashIfEmpty(prev))
	if slices.Contains(releases, tag) {
		r.Note("%s already has a %s release", tag, forgeFor(p).Name())
		return rp, nil
	}
	notes := ""
	if prev != "" {
		if notes, err = writeChangeNotes(u, prev, tag); err != nil {
			return nil, err
		}
	}
	if notes == "" {
		if notes, err = tagNotes(p, tag); err != nil {
			return nil, err
		}
	}
	if notes != "" {
		defer os.Remove(notes)
	}
	if u.NpmPublish() == "direct" {
		if err := checkNpmLogin(p, r, rp.Npm); err != nil {
			return nil, err
		}
	}
	if err := publishNotes(u, r, v, notes); err != nil {
		return nil, err
	}
	r.Env = append(r.Env, "V="+v, "NOTES="+notes)
	opts.Resume, opts.NoForgeRelease = true, false
	return rp, g.publishSteps(u, r, rp, notes, opts)
}

// publishNotes adds v's entry to the changelog, and its notes file, from the release's notes, as
// release --notes does. It pushes them in a "release: notes for v" commit, which dagbump doesn't
// count as unreleased and devci skips. A version whose entry exists, as after release --notes or
// a publish that failed after pushing, is left alone. So is a repo with no changelog or notes
// file, or one that sets notes.changelog: none.
func publishNotes(u *Unit, r *Runner, v, notes string) error {
	if notes == "" {
		return nil
	}
	changelog, file := notesTargets(u, v)
	p := u.Project
	if changelog != "" {
		if b, _ := os.ReadFile(filepath.Join(p.Dir, changelog)); strings.Contains(string(b), "## ["+v+"]") {
			r.Note("%s already has a %s entry", changelog, v)
			return nil
		}
	} else if file == "" {
		return nil
	} else if _, err := os.Stat(filepath.Join(p.Dir, file)); err == nil {
		r.Note("%s exists already", file)
		return nil
	}
	if err := writeNotes(u, r, v, notes); err != nil {
		return err
	}
	if err := r.Step(p.Dir, "git commit -q -m "+shellQuote("release: notes for "+v)); err != nil {
		return err
	}
	return r.Step(p.Dir, "git push origin HEAD:"+p.DefaultBranch)
}

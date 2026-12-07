package dagbump

import (
	"fmt"
	"os"
	"path"
	"strings"
)

// Resume finishes a release that failed after its tags were pushed, for
// example when npm publish failed (issue 76). It reads what was released
// from git, not from a plan: the version is opts.Version or the unit's
// latest tag, the tags are the unit's tags at that version, the packages
// are those whose package.json at the tag holds it, and the notes are the
// first tag's annotation. It refuses unless the first tag is on origin and
// origin's default branch contains it. Then it runs publishSteps, which
// skips what is already done.
func (g *Graph) Resume(u *Unit, r *Runner, opts ReleaseOptions) (*ReleasePlan, error) {
	p := u.Project
	r.Env, r.Base = g.goEnv(), p.Dir
	v := opts.Version
	if v == "" {
		v = u.Version
	}
	if v == "" {
		return nil, fmt.Errorf("%s has no release to resume; give --version", u.Name)
	}
	rp, err := resumePlan(u, v)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(r.Out, "resume %s %s\n  tags: %s\n", u.Name, v, strings.Join(rp.Tags, " "))
	if err := tagsOnOrigin(p, rp.Tags); err != nil {
		return nil, err
	}
	if u.NpmPublish() == "direct" {
		if err := checkNpmLogin(p, r, rp.Npm); err != nil {
			return nil, err
		}
	}
	notes, err := tagNotes(p, rp.Tags[0])
	if err != nil {
		return nil, err
	}
	if notes != "" {
		defer os.Remove(notes)
	}
	r.Env = append(r.Env, "V="+v, "NOTES="+notes)
	opts.Resume = true
	return rp, g.publishSteps(u, r, rp, notes, opts)
}

// resumePlan rebuilds the ReleasePlan of a release already tagged at v.
func resumePlan(u *Unit, v string) (*ReleasePlan, error) {
	p := u.Project
	rp := &ReleasePlan{Version: v}
	seen := map[string]bool{}
	add := func(prefix string) {
		t := TagName(prefix, v)
		if !seen[t] && p.HasTag(t) {
			seen[t] = true
			rp.Tags = append(rp.Tags, t)
		}
	}
	add(u.PrimaryPrefix())
	for _, m := range u.Modules {
		add(m.TagPrefix)
		if p.HasTag(TagName(m.TagPrefix, v)) {
			rp.Modules = append(rp.Modules, m)
		}
	}
	if len(rp.Tags) == 0 {
		return nil, fmt.Errorf("%s has no tag at %s to resume", u.Name, v)
	}
	for _, n := range u.PublicNpm() {
		data, err := git(p.Dir, "show", rp.Tags[0]+":"+path.Join(n.Dir, "package.json"))
		if err != nil {
			continue
		}
		if got, err := readJSONString([]byte(data), "version"); err == nil && got == strings.TrimPrefix(v, "v") {
			rp.Npm = append(rp.Npm, n)
		}
	}
	return rp, nil
}

// tagsOnOrigin fails unless each tag is on origin, pointing at the same
// commit as here, and origin's default branch contains the first one.
func tagsOnOrigin(p *Project, tags []string) error {
	if _, err := git(p.Dir, "fetch", "--quiet", "origin", p.DefaultBranch); err != nil {
		return err
	}
	for _, t := range tags {
		local, err := git(p.Dir, "rev-parse", t+"^{commit}")
		if err != nil {
			return err
		}
		out, err := git(p.Dir, "ls-remote", "--tags", "origin", "refs/tags/"+t, "refs/tags/"+t+"^{}")
		if err != nil {
			return err
		}
		remote := ""
		for _, line := range strings.Split(out, "\n") {
			if hash, ref, ok := strings.Cut(line, "\t"); ok && (remote == "" || strings.HasSuffix(ref, "^{}")) {
				remote = hash
			}
		}
		if remote == "" {
			return fmt.Errorf("tag %s of %s is not on origin; the release stopped before its push, so rerun it instead of resuming", t, p.Name)
		}
		if remote != local {
			return fmt.Errorf("tag %s of %s points at %s on origin and %s here", t, p.Name, remote[:12], local[:12])
		}
	}
	if _, err := git(p.Dir, "merge-base", "--is-ancestor", tags[0], "origin/"+p.DefaultBranch); err != nil {
		return fmt.Errorf("origin/%s of %s does not contain %s; land the release commit before resuming", p.DefaultBranch, p.Name, tags[0])
	}
	return nil
}

// tagNotes writes the annotation of tag to a temporary file and returns its
// path, or "" when the annotation is only the tag name, which is what a
// release without notes writes. The signature is left out.
func tagNotes(p *Project, tag string) (string, error) {
	text, err := git(p.Dir, "tag", "-l", "--format=%(contents)", tag)
	if err != nil {
		return "", err
	}
	sig, err := git(p.Dir, "tag", "-l", "--format=%(contents:signature)", tag)
	if err != nil {
		return "", err
	}
	text = strings.TrimSpace(strings.TrimSuffix(text, sig))
	if text == "" || text == tag {
		return "", nil
	}
	f, err := os.CreateTemp("", "dagbump-notes-*.md")
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.WriteString(text + "\n"); err != nil {
		return "", err
	}
	return f.Name(), nil
}

package dagbump

import (
	"fmt"
	"strings"

	"golang.org/x/mod/semver"
)

// Forge is the code host behind a repo's origin: where releases and pull
// requests live. Release and PR mode reach it only through this interface.
type Forge interface {
	// Name is the forge's name in messages, such as "GitHub".
	Name() string
	// Repo returns the repo's path on the forge (owner/name), or an error
	// when p's origin is not on this forge.
	Repo(p *Project) (string, error)
	// Release creates the release for tag unless one exists. notes is a
	// file of release notes; empty asks the forge to generate them.
	Release(r *Runner, p *Project, tag, v, notes string) error
	// Releases returns the tags of the published releases whose tag is
	// prefix's (TagName(prefix, v)), skipping drafts and prereleases.
	Releases(p *Project, prefix string) ([]string, error)
	// Private reports whether the repo is private or internal, so a public
	// Go proxy can't serve its modules.
	Private(p *Project) (bool, error)
	// CheckMergeCommits returns an error when the repo refuses merge
	// commits, which PR mode needs.
	CheckMergeCommits(p *Project) error
	// FindPR returns the number of the open PR from branch, or "".
	FindPR(p *Project, branch string) (string, error)
	// CreatePR opens a PR from branch into base, with the body read from
	// bodyFile ("<notes>" in a dry run).
	CreatePR(r *Runner, p *Project, base, branch, title, bodyFile string) error
	// PRURL is the web address of PR num.
	PRURL(p *Project, num string) string
	// Checks reads PR num's checks: how many are pending, the names of
	// failed or cancelled ones, and whether there are any at all.
	Checks(p *Project, num string) (pending int, failed []string, any bool, err error)
	// MergePR merges PR num with a merge commit ("<n>" in a dry run).
	MergePR(r *Runner, p *Project, num string) error

	// env is the environment the forge CLI gets for host, with token when
	// the manifest gives one ("" otherwise).
	env(host, token string) []string
}

// forgeFor returns the forge for p's origin: the manifest's hosts.<host>.forge
// when set, else GitLab for gitlab.com and GitHub for any other host.
func forgeFor(p *Project) Forge {
	switch p.hosts[p.host()].Forge {
	case "gitlab":
		return gitlab{}
	case "github":
		return github{}
	}
	if p.host() == "gitlab.com" {
		return gitlab{}
	}
	return github{}
}

// github drives GitHub and GitHub Enterprise through the gh CLI.
type github struct{}

func (github) Name() string { return "GitHub" }

// env passes the token as GH_TOKEN for github.com and *.ghe.com, and as
// GH_ENTERPRISE_TOKEN with GH_HOST for a GitHub Enterprise Server.
func (github) env(host, token string) []string {
	if token == "" {
		return nil
	}
	if host == "github.com" || strings.HasSuffix(host, ".ghe.com") {
		return []string{"GH_TOKEN=" + token}
	}
	return []string{"GH_ENTERPRISE_TOKEN=" + token, "GH_HOST=" + host}
}

func (github) Repo(p *Project) (string, error) {
	parts := strings.Split(p.Remote, "/")
	if len(parts) != 3 || parts[0] != "github.com" {
		return "", fmt.Errorf("PR mode needs a github.com origin; %s has %q", p.Name, p.Remote)
	}
	return parts[1] + "/" + parts[2], nil
}

func (github) Release(r *Runner, p *Project, tag, v, notes string) error {
	cmd := fmt.Sprintf("gh release view %s >/dev/null 2>&1 || gh release create %s --verify-tag --title %s", tag, tag, tag)
	if notes != "" {
		cmd += " --notes-file " + shellQuote(notes)
	} else {
		cmd += " --generate-notes"
	}
	if semver.Prerelease(v) != "" {
		cmd += " --prerelease"
	}
	return forgeStep(r, p, p.Dir, cmd)
}

func (g github) Private(p *Project) (bool, error) {
	repo, err := g.Repo(p)
	if err != nil {
		return false, err
	}
	out, err := forgeRun(p, "gh", "repo", "view", repo, "--json", "visibility", "--jq", ".visibility")
	if err != nil {
		return false, err
	}
	return out == "PRIVATE" || out == "INTERNAL", nil
}

func (github) Releases(p *Project, prefix string) ([]string, error) {
	out, err := forgeRun(p, "gh", "release", "list", "--exclude-drafts", "--exclude-pre-releases", "--limit", "100",
		"--json", "tagName", "--jq", ".[].tagName")
	if err != nil {
		return nil, err
	}
	return stableReleases(strings.Fields(out), prefix), nil
}

// stableReleases keeps the tags that are prefix's and carry a stable
// version.
func stableReleases(tags []string, prefix string) []string {
	var keep []string
	for _, t := range tags {
		if v := tagVersion(t, prefix); v != "" && semver.Prerelease(v) == "" {
			keep = append(keep, t)
		}
	}
	return keep
}

// tagVersion is the version in tag when tag is prefix's, else "".
func tagVersion(tag, prefix string) string {
	v := tag
	if prefix != "" {
		var ok bool
		if v, ok = strings.CutPrefix(tag, prefix+"/"); !ok {
			return ""
		}
	}
	if !semver.IsValid(v) || strings.Contains(v, "/") {
		return ""
	}
	return v
}

// releaseBefore picks the highest release below v, or "".
func releaseBefore(releases []string, prefix, v string) string {
	best, bestV := "", ""
	for _, t := range releases {
		tv := tagVersion(t, prefix)
		if tv == "" || semver.Compare(tv, v) >= 0 {
			continue
		}
		if bestV == "" || semver.Compare(tv, bestV) > 0 {
			best, bestV = t, tv
		}
	}
	return best
}

func (g github) CheckMergeCommits(p *Project) error {
	repo, err := g.Repo(p)
	if err != nil {
		return err
	}
	allow, err := forgeRun(p, "gh", "api", "repos/"+repo, "--jq", ".allow_merge_commit")
	if err != nil {
		return err
	}
	if allow != "true" {
		return fmt.Errorf("PR mode merges with a merge commit, and %s does not allow them; turn on \"Allow merge commits\" in its settings", repo)
	}
	return nil
}

func (github) FindPR(p *Project, branch string) (string, error) {
	return forgeRun(p, "gh", "pr", "list", "--head", branch, "--state", "open", "--json", "number", "--jq", `.[0].number // ""`)
}

func (github) CreatePR(r *Runner, p *Project, base, branch, title, bodyFile string) error {
	body := bodyFile
	if body != "<notes>" {
		body = shellQuote(body)
	}
	return forgeStep(r, p, p.Dir, fmt.Sprintf("gh pr create --base %s --head %s --title %s --body-file %s", base, branch, shellQuote(title), body))
}

func (g github) PRURL(p *Project, num string) string {
	repo, _ := g.Repo(p)
	return fmt.Sprintf("https://github.com/%s/pull/%s", repo, num)
}

func (github) Checks(p *Project, num string) (int, []string, bool, error) {
	out, err := forgeRun(p, "gh", "pr", "checks", num, "--json", "name,bucket", "--jq", `.[] | .bucket + " " + .name`)
	if err != nil && out == "" && !strings.Contains(err.Error(), "no checks reported") {
		return 0, nil, false, err
	}
	pending, failed := 0, []string{}
	for _, line := range strings.Split(out, "\n") {
		bucket, name, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch bucket {
		case "fail", "cancel":
			failed = append(failed, name)
		case "pending":
			pending++
		}
	}
	return pending, failed, out != "", nil
}

func (github) MergePR(r *Runner, p *Project, num string) error {
	return forgeStep(r, p, p.Dir, "gh pr merge "+num+" --merge")
}

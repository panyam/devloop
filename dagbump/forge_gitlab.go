package dagbump

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// gitlab drives GitLab and self-hosted GitLab through the glab CLI. A
// merge request plays the part of a PR, and its head pipeline the checks.
type gitlab struct{}

func (gitlab) Name() string { return "GitLab" }

// env turns off glab's prompts always, and passes the token as
// GITLAB_TOKEN with GITLAB_HOST, the only host glab sends it to.
func (gitlab) env(host, token string) []string {
	env := []string{"GLAB_NO_PROMPT=1"}
	if token != "" {
		env = append(env, "GITLAB_TOKEN="+token, "GITLAB_HOST="+host)
	}
	return env
}

// Repo is the project's full path, which may include subgroups.
func (gitlab) Repo(p *Project) (string, error) {
	_, path, _ := strings.Cut(p.Remote, "/")
	if strings.Count(path, "/") < 1 {
		return "", fmt.Errorf("%s's origin %q is not a GitLab project path", p.Name, p.Remote)
	}
	return path, nil
}

func (g gitlab) apiPath(p *Project, rest string) (string, error) {
	repo, err := g.Repo(p)
	if err != nil {
		return "", err
	}
	return "projects/" + url.PathEscape(repo) + rest, nil
}

// Release creates the release, or updates the one already at tag, which
// keeps a rerun safe. GitLab has no prerelease flag, so v is unused.
func (gitlab) Release(r *Runner, p *Project, tag, v, notes string) error {
	cmd := fmt.Sprintf("glab release create %s --name %s", tag, tag)
	if notes != "" {
		cmd += " --notes-file " + shellQuote(notes)
	} else {
		cmd += " --notes " + tag
	}
	return forgeStep(r, p, p.Dir, cmd)
}

// Private reads the project's visibility through the API.
func (g gitlab) Private(p *Project) (bool, error) {
	path, err := g.apiPath(p, "")
	if err != nil {
		return false, err
	}
	out, err := forgeRun(p, "glab", "api", path)
	if err != nil {
		return false, err
	}
	var proj struct {
		Visibility string `json:"visibility"`
	}
	if err := json.Unmarshal([]byte(out), &proj); err != nil {
		return false, fmt.Errorf("glab api %s: %w", path, err)
	}
	return proj.Visibility == "private" || proj.Visibility == "internal", nil
}

// Releases reads the project's releases through the API. GitLab has no
// drafts or prerelease flag, so a semver prerelease tag is skipped.
func (g gitlab) Releases(p *Project, prefix string) ([]string, error) {
	path, err := g.apiPath(p, "/releases?per_page=100")
	if err != nil {
		return nil, err
	}
	out, err := forgeRun(p, "glab", "api", path)
	if err != nil {
		return nil, err
	}
	var releases []struct {
		Tag string `json:"tag_name"`
	}
	if err := json.Unmarshal([]byte(out), &releases); err != nil {
		return nil, fmt.Errorf("glab api %s: %w", path, err)
	}
	var tags []string
	for _, r := range releases {
		tags = append(tags, r.Tag)
	}
	return stableReleases(tags, prefix), nil
}

// CheckMergeCommits refuses a project whose merge method is ff, which
// merges without a merge commit. merge and rebase_merge both make one.
func (g gitlab) CheckMergeCommits(p *Project) error {
	path, err := g.apiPath(p, "")
	if err != nil {
		return err
	}
	out, err := forgeRun(p, "glab", "api", path)
	if err != nil {
		return err
	}
	var proj struct {
		MergeMethod string `json:"merge_method"`
	}
	if err := json.Unmarshal([]byte(out), &proj); err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	if proj.MergeMethod == "ff" {
		repo, _ := g.Repo(p)
		return fmt.Errorf("PR mode merges with a merge commit, and %s merges fast-forward only; set its merge method to \"Merge commit\"", repo)
	}
	return nil
}

func (gitlab) FindPR(p *Project, branch string) (string, error) {
	out, err := forgeRun(p, "glab", "mr", "list", "--source-branch", branch, "--output", "json")
	if err != nil {
		return "", err
	}
	var mrs []struct {
		IID int `json:"iid"`
	}
	if err := json.Unmarshal([]byte(out), &mrs); err != nil {
		return "", fmt.Errorf("reading glab mr list: %w", err)
	}
	if len(mrs) == 0 {
		return "", nil
	}
	return fmt.Sprint(mrs[0].IID), nil
}

func (gitlab) CreatePR(r *Runner, p *Project, base, branch, title, bodyFile string) error {
	body := bodyFile
	if body != "<notes>" {
		body = shellQuote(body)
	}
	return forgeStep(r, p, p.Dir, fmt.Sprintf("glab mr create --source-branch %s --target-branch %s --title %s --description-file %s --yes",
		branch, base, shellQuote(title), body))
}

func (g gitlab) PRURL(p *Project, num string) string {
	repo, _ := g.Repo(p)
	return fmt.Sprintf("https://%s/%s/-/merge_requests/%s", p.host(), repo, num)
}

// Checks reads the merge request's head pipeline. A failed or canceled
// pipeline lists its failed and canceled jobs.
func (g gitlab) Checks(p *Project, num string) (int, []string, bool, error) {
	path, err := g.apiPath(p, "/merge_requests/"+num)
	if err != nil {
		return 0, nil, false, err
	}
	out, err := forgeRun(p, "glab", "api", path)
	if err != nil {
		return 0, nil, false, err
	}
	var mr struct {
		HeadPipeline *struct {
			ID     int    `json:"id"`
			Status string `json:"status"`
		} `json:"head_pipeline"`
	}
	if err := json.Unmarshal([]byte(out), &mr); err != nil {
		return 0, nil, false, fmt.Errorf("reading %s: %w", path, err)
	}
	pl := mr.HeadPipeline
	if pl == nil {
		return 0, nil, false, nil
	}
	switch pl.Status {
	case "success", "skipped", "manual":
		return 0, nil, true, nil
	case "failed", "canceled":
		return 0, g.failedJobs(p, pl.ID), true, nil
	}
	return 1, nil, true, nil
}

func (g gitlab) failedJobs(p *Project, pipeline int) []string {
	fallback := []string{fmt.Sprintf("pipeline %d", pipeline)}
	path, err := g.apiPath(p, fmt.Sprintf("/pipelines/%d/jobs", pipeline))
	if err != nil {
		return fallback
	}
	out, err := forgeRun(p, "glab", "api", path)
	if err != nil {
		return fallback
	}
	var jobs []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	if json.Unmarshal([]byte(out), &jobs) != nil {
		return fallback
	}
	var names []string
	for _, j := range jobs {
		if j.Status == "failed" || j.Status == "canceled" {
			names = append(names, j.Name)
		}
	}
	if len(names) == 0 {
		return fallback
	}
	return names
}

// MergePR merges now: dagbump already waited for the pipeline, and glab
// would otherwise set auto-merge on a running one.
func (gitlab) MergePR(r *Runner, p *Project, num string) error {
	return forgeStep(r, p, p.Dir, "glab mr merge "+num+" --yes --auto-merge=false")
}

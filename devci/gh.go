package devci

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path"
	"slices"
	"sort"
	"strings"
	"time"
)

// GH is GitHub through the gh CLI, logged in as whoever runs the daemon. With App set, reads use
// the App's installation token where the App is installed (see api).
type GH struct {
	App *App
}

// HasCommit asks GitHub for the commit. Any error, such as a 422 before the push lands, is a no.
func (g GH) HasCommit(repo, sha string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err := g.api(ctx, "HasCommit", repo, true, nil, "repos/"+repo+"/commits/"+sha, "--silent")
	return err == nil
}

// Status posts a commit status under context.
func (g GH) Status(repo, sha, statusContext, state, description string) error {
	if len(description) > 140 {
		description = description[:140]
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err := g.api(ctx, "Status", repo, false, nil, "-X", "POST", "repos/"+repo+"/statuses/"+sha,
		"-f", "state="+state, "-f", "context="+statusContext, "-f", "description="+description)
	return err
}

// Commit reads the PRs that contain sha, its check runs, and its statuses other than ci/local.
func (g GH) Commit(repo, sha string) (CommitInfo, error) {
	var info CommitInfo
	var prs []struct {
		Number   int    `json:"number"`
		Title    string `json:"title"`
		State    string `json:"state"`
		MergedAt string `json:"merged_at"`
		URL      string `json:"html_url"`
	}
	if err := g.json(&prs, "Commit/pulls", repo, "repos/"+repo+"/commits/"+sha+"/pulls"); err != nil {
		return info, err
	}
	for _, p := range prs {
		state := p.State
		if p.MergedAt != "" {
			state = "merged"
		}
		info.PRs = append(info.PRs, PR{Number: p.Number, Title: p.Title, State: state, URL: p.URL})
	}
	var runs struct {
		CheckRuns []struct {
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			URL        string `json:"html_url"`
		} `json:"check_runs"`
	}
	if err := g.json(&runs, "Commit/check-runs", repo, "repos/"+repo+"/commits/"+sha+"/check-runs?per_page=100"); err != nil {
		return info, err
	}
	for _, r := range runs.CheckRuns {
		state := r.Status
		if r.Status == "completed" {
			state = r.Conclusion
		}
		info.Checks = append(info.Checks, Check{Name: r.Name, State: state, URL: r.URL})
	}
	var status struct {
		Statuses []struct {
			Context string `json:"context"`
			State   string `json:"state"`
			URL     string `json:"target_url"`
		} `json:"statuses"`
	}
	if err := g.json(&status, "Commit/status", repo, "repos/"+repo+"/commits/"+sha+"/status"); err != nil {
		return info, err
	}
	for _, st := range status.Statuses {
		if st.Context != Context && st.Context != HeavyContext {
			info.Checks = append(info.Checks, Check{Name: st.Context, State: st.State, URL: st.URL})
		}
	}
	return info, nil
}

// json reads path, a GET, into v.
func (g GH) json(v any, kind, repo, path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := g.api(ctx, kind, repo, true, nil, path)
	if err != nil {
		return fmt.Errorf("gh api %s: %w", path, err)
	}
	return json.Unmarshal(out, v)
}

// BranchHead reads the branch's commit on GitHub.
func (g GH) BranchHead(repo, branch string) (string, error) {
	var b struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := g.json(&b, "BranchHead", repo, "repos/"+repo+"/branches/"+branch); err != nil {
		return "", err
	}
	return b.Commit.SHA, nil
}

// Dispatch runs `gh workflow run <workflow> --ref <ref>`.
func (GH) Dispatch(repo, workflow, ref string) error {
	apiUsage.add("Dispatch", "user")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "gh", "workflow", "run", workflow, "-R", repo, "--ref", ref).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Public reads the repo's visibility.
func (g GH) Public(repo string) (bool, error) {
	var r struct {
		Private bool `json:"private"`
	}
	if err := g.json(&r, "Repo", repo, "repos/"+repo); err != nil {
		return false, err
	}
	return !r.Private, nil
}

// WorkflowRuns reads the workflow_dispatch runs on sha.
func (g GH) WorkflowRuns(repo, sha string) ([]WorkflowRun, error) {
	var r struct {
		Runs []struct {
			ID         int64     `json:"id"`
			Path       string    `json:"path"`
			Status     string    `json:"status"`
			Conclusion string    `json:"conclusion"`
			URL        string    `json:"html_url"`
			Created    time.Time `json:"created_at"`
		} `json:"workflow_runs"`
	}
	if err := g.json(&r, "WorkflowRuns", repo, "repos/"+repo+"/actions/runs?event=workflow_dispatch&per_page=100&head_sha="+sha); err != nil {
		return nil, err
	}
	var out []WorkflowRun
	for _, x := range r.Runs {
		state := x.Status
		if x.Status == "completed" {
			state = x.Conclusion
		}
		out = append(out, WorkflowRun{ID: x.ID, File: path.Base(x.Path), State: state, URL: x.URL, Created: x.Created})
	}
	return out, nil
}

// CancelRun cancels a workflow run.
func (g GH) CancelRun(repo string, id int64) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err := g.api(ctx, "CancelRun", repo, false, nil, "-X", "POST", fmt.Sprintf("repos/%s/actions/runs/%d/cancel", repo, id))
	return err
}

// Mode reads the repo's CI_MODE variable. A repo without one answers 404, which is github mode.
func (g GH) Variable(repo, name string) (string, error) {
	var v struct {
		Value string `json:"value"`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := g.api(ctx, "Variable", repo, true, nil, "repos/"+repo+"/actions/variables/"+name)
	if err != nil {
		if strings.Contains(string(out), "Not Found") {
			return "", nil
		}
		return "", fmt.Errorf("reading %s's %s: %w", repo, name, err)
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return "", err
	}
	return v.Value, nil
}

// UploadSARIF gzips and base64-encodes a SARIF file, as code scanning wants it, and posts it with
// gh, whose token needs the repo or security_events scope.
func (g GH) UploadSARIF(repo, sha, ref, path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	zw.Write(raw)
	zw.Close()
	body, _ := json.Marshal(map[string]string{"commit_sha": sha, "ref": ref, "sarif": base64.StdEncoding.EncodeToString(gz.Bytes())})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, err = g.api(ctx, "UploadSARIF", repo, false, bytes.NewReader(body), "-X", "POST", "repos/"+repo+"/code-scanning/sarifs", "--input", "-")
	return err
}

// PRs reads the 50 most recently updated pull requests.
func (g GH) PRs(repo string) ([]PRInfo, error) {
	var raw []struct {
		Number         int        `json:"number"`
		Title          string     `json:"title"`
		State          string     `json:"state"`
		MergedAt       *time.Time `json:"merged_at"`
		MergeCommitSHA string     `json:"merge_commit_sha"`
		URL            string     `json:"html_url"`
		AutoMerge      any        `json:"auto_merge"`
		Head           struct {
			SHA string `json:"sha"`
			Ref string `json:"ref"`
		} `json:"head"`
	}
	if err := g.json(&raw, "PRs", repo, "repos/"+repo+"/pulls?state=all&sort=updated&direction=desc&per_page=50"); err != nil {
		return nil, err
	}
	out := make([]PRInfo, 0, len(raw))
	for _, p := range raw {
		pr := PRInfo{Number: p.Number, Title: p.Title, State: p.State, URL: p.URL, Head: p.Head.SHA, Branch: p.Head.Ref, Auto: p.AutoMerge != nil}
		// An open PR's merge_commit_sha is GitHub's test merge, not a commit on the branch.
		if p.MergedAt != nil {
			pr.State, pr.Merge, pr.MergedAt = "merged", p.MergeCommitSHA, *p.MergedAt
		}
		out = append(out, pr)
	}
	return out, nil
}

// QueuedPRs reads up to 100 open pull requests, oldest first, and keeps those labelled label.
// One call covers a queue, since the pulls list carries each PR's labels and head.
func (g GH) QueuedPRs(repo, label string) ([]PRInfo, error) {
	var raw []struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
		URL    string `json:"html_url"`
		Labels []struct {
			Name string `json:"name"`
		} `json:"labels"`
		Head struct {
			SHA string `json:"sha"`
			Ref string `json:"ref"`
		} `json:"head"`
	}
	if err := g.json(&raw, "QueuedPRs", repo, "repos/"+repo+"/pulls?state=open&sort=created&direction=asc&per_page=100"); err != nil {
		return nil, err
	}
	var out []PRInfo
	for _, p := range raw {
		for _, l := range p.Labels {
			if l.Name == label {
				out = append(out, PRInfo{Number: p.Number, Title: p.Title, State: "open", URL: p.URL, Head: p.Head.SHA, Branch: p.Head.Ref})
				break
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out, nil
}

// RequiredChecks reads the branch's required status checks. GitHub answers 404 for a branch
// without protection, or without required checks.
func (g GH) RequiredChecks(repo, branch string) ([]string, error) {
	var v struct {
		Contexts []string `json:"contexts"`
		Checks   []struct {
			Context string `json:"context"`
		} `json:"checks"`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := g.api(ctx, "RequiredChecks", repo, true, nil, "repos/"+repo+"/branches/"+branch+"/protection/required_status_checks")
	if err != nil {
		if strings.Contains(string(out), "Not Found") || strings.Contains(err.Error(), "HTTP 404") {
			return nil, nil
		}
		return nil, fmt.Errorf("reading %s's required checks on %s: %w", repo, branch, err)
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return nil, err
	}
	names := append([]string(nil), v.Contexts...)
	for _, c := range v.Checks {
		if !slices.Contains(names, c.Context) {
			names = append(names, c.Context)
		}
	}
	return names, nil
}

// RemoveLabel deletes the label from the PR's issue. GitHub answers 404 when it isn't there.
func (g GH) RemoveLabel(repo string, pr int, label string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := g.api(ctx, "RemoveLabel", repo, false, nil, "-X", "DELETE", fmt.Sprintf("repos/%s/issues/%d/labels/%s", repo, pr, label))
	if err != nil && !strings.Contains(string(out), "Not Found") && !strings.Contains(err.Error(), "HTTP 404") {
		return err
	}
	return nil
}

// Releases reads the 30 newest GitHub Releases.
func (g GH) Releases(repo string) ([]ReleaseInfo, error) {
	var raw []struct {
		Tag        string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
		URL        string `json:"html_url"`
	}
	if err := g.json(&raw, "Releases", repo, "repos/"+repo+"/releases?per_page=30"); err != nil {
		return nil, err
	}
	out := make([]ReleaseInfo, 0, len(raw))
	for _, r := range raw {
		out = append(out, ReleaseInfo{Tag: r.Tag, Draft: r.Draft, Prerelease: r.Prerelease, URL: r.URL})
	}
	return out, nil
}

// FindComment pages through the PR's comments for the one that starts with marker.
func (g GH) FindComment(repo string, pr int, marker string) (int64, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := g.api(ctx, "FindComment", repo, true, nil, "--paginate", fmt.Sprintf("repos/%s/issues/%d/comments?per_page=100", repo, pr),
		"--jq", `.[] | select(.body | startswith("`+marker+`")) | {id, body}`)
	if err != nil {
		return 0, "", fmt.Errorf("reading #%d's comments: %w", pr, err)
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	if line == "" {
		return 0, "", nil
	}
	var c struct {
		ID   int64  `json:"id"`
		Body string `json:"body"`
	}
	if err := json.Unmarshal([]byte(line), &c); err != nil {
		return 0, "", err
	}
	return c.ID, c.Body, nil
}

// PutComment edits the comment, or creates one on the PR when id is 0.
func (g GH) PutComment(repo string, pr int, id int64, body string) error {
	path, method := fmt.Sprintf("repos/%s/issues/%d/comments", repo, pr), "POST"
	if id != 0 {
		path, method = fmt.Sprintf("repos/%s/issues/comments/%d", repo, id), "PATCH"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := g.api(ctx, "PutComment", repo, false, strings.NewReader(body), "-X", method, path, "-F", "body=@-")
	return err
}

// CreatePR opens a pull request with the API, so it needs no local checkout of the branch.
func (g GH) CreatePR(repo, head, base, title, body string) (PR, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := g.api(ctx, "CreatePR", repo, false, nil, "-X", "POST", "repos/"+repo+"/pulls",
		"-f", "title="+title, "-f", "head="+head, "-f", "base="+base, "-f", "body="+body)
	if err != nil {
		return PR{}, err
	}
	var p struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
		URL    string `json:"html_url"`
	}
	if err := json.Unmarshal(out, &p); err != nil {
		return PR{}, err
	}
	return PR{Number: p.Number, Title: p.Title, State: "open", URL: p.URL}, nil
}

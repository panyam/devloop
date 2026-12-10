package serve

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// GH is GitHub through the gh CLI, logged in as whoever runs the daemon.
type GH struct{}

// HasCommit asks GitHub for the commit. Any error, such as a 422 before the push lands, is a no.
func (GH) HasCommit(repo, sha string) bool {
	return exec.Command("gh", "api", "repos/"+repo+"/commits/"+sha, "--silent").Run() == nil
}

// Status posts a commit status under context.
func (GH) Status(repo, sha, context, state, description string) error {
	if len(description) > 140 {
		description = description[:140]
	}
	out, err := exec.Command("gh", "api", "-X", "POST", "repos/"+repo+"/statuses/"+sha,
		"-f", "state="+state, "-f", "context="+context, "-f", "description="+description).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Commit reads the PRs that contain sha, its check runs, and its statuses other than ci/local.
func (GH) Commit(repo, sha string) (CommitInfo, error) {
	var info CommitInfo
	var prs []struct {
		Number   int    `json:"number"`
		Title    string `json:"title"`
		State    string `json:"state"`
		MergedAt string `json:"merged_at"`
		URL      string `json:"html_url"`
	}
	if err := ghJSON(&prs, "repos/"+repo+"/commits/"+sha+"/pulls"); err != nil {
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
	if err := ghJSON(&runs, "repos/"+repo+"/commits/"+sha+"/check-runs?per_page=100"); err != nil {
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
	if err := ghJSON(&status, "repos/"+repo+"/commits/"+sha+"/status"); err != nil {
		return info, err
	}
	for _, st := range status.Statuses {
		if st.Context != Context && st.Context != HeavyContext {
			info.Checks = append(info.Checks, Check{Name: st.Context, State: st.State, URL: st.URL})
		}
	}
	return info, nil
}

func ghJSON(v any, path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "gh", "api", path).Output()
	if err != nil {
		return fmt.Errorf("gh api %s: %w", path, err)
	}
	return json.Unmarshal(out, v)
}

// BranchHead reads the branch's commit on GitHub.
func (GH) BranchHead(repo, branch string) (string, error) {
	var b struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := ghJSON(&b, "repos/"+repo+"/branches/"+branch); err != nil {
		return "", err
	}
	return b.Commit.SHA, nil
}

// Dispatch runs `gh workflow run <workflow> --ref <ref>`.
func (GH) Dispatch(repo, workflow, ref string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "gh", "workflow", "run", workflow, "-R", repo, "--ref", ref).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Mode reads the repo's CI_MODE variable. A repo without one answers 404, which is github mode.
func (GH) Mode(repo string) (string, error) {
	var v struct {
		Value string `json:"value"`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "gh", "api", "repos/"+repo+"/actions/variables/CI_MODE").Output()
	if err != nil {
		if strings.Contains(string(out), "Not Found") {
			return "", nil
		}
		return "", fmt.Errorf("reading %s's CI_MODE: %w", repo, err)
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return "", err
	}
	return v.Value, nil
}

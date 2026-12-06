package forgemirror

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
)

// SourceRepo is one GitHub repo.
type SourceRepo struct {
	Owner, Name, Description string
	Private                  bool
	// DefaultBranch is GitHub's default branch, or "" for an empty repo.
	DefaultBranch string
}

// FullName is owner/name.
func (r SourceRepo) FullName() string { return r.Owner + "/" + r.Name }

// Source is where the mirrors come from.
type Source interface {
	// List returns owner's non-fork repos.
	List(owner string) ([]SourceRepo, error)
	// Lookup returns the repo's current owner/name, which differs from
	// fullName after a rename, or ErrNotFound when the repo is gone.
	Lookup(fullName string) (string, error)
	// URL is the repo's git URL.
	URL(owner, name string) string
}

// GitHub reads repos through the gh CLI, which supplies the credentials.
type GitHub struct{}

func (GitHub) List(owner string) ([]SourceRepo, error) {
	out, err := exec.Command("gh", "repo", "list", owner, "--source", "--limit", "1000",
		"--json", "name,visibility,description,defaultBranchRef").Output()
	if err != nil {
		return nil, fmt.Errorf("gh repo list %s: %w", owner, exitDetail(err))
	}
	var rows []struct {
		Name, Visibility, Description string
		DefaultBranchRef              struct{ Name string }
	}
	if err := json.Unmarshal(out, &rows); err != nil {
		return nil, fmt.Errorf("gh repo list %s: %w", owner, err)
	}
	repos := make([]SourceRepo, 0, len(rows))
	for _, r := range rows {
		repos = append(repos, SourceRepo{Owner: owner, Name: r.Name, Description: r.Description,
			Private: !strings.EqualFold(r.Visibility, "public"), DefaultBranch: r.DefaultBranchRef.Name})
	}
	return repos, nil
}

func (GitHub) Lookup(fullName string) (string, error) {
	cmd := exec.Command("gh", "api", "repos/"+fullName, "--jq", ".full_name")
	var errb bytes.Buffer
	cmd.Stderr = &errb
	out, err := cmd.Output()
	if err != nil {
		if strings.Contains(errb.String(), "HTTP 404") {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("gh api repos/%s: %v: %s", fullName, err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

func (GitHub) URL(owner, name string) string {
	return "https://github.com/" + owner + "/" + name + ".git"
}

func exitDetail(err error) error {
	if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(ee.Stderr)))
	}
	return err
}

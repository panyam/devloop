package devci

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
)

// HeavyWorkflow is one of the repo's release workflows: triggered by `release:` and runnable
// by hand through `workflow_dispatch:`. A release runs these; a dispatch runs them without one.
type HeavyWorkflow struct {
	File string `json:"file"` // the file name under .github/workflows
	Name string `json:"name"`
	// Publishes is set when the workflow can deploy or publish: it asks for pages, id-token,
	// packages or contents write, pushes an image, or runs npm publish or a Pages deploy. The run
	// page leaves those unticked.
	Publishes bool `json:"publishes"`
}

// Heavy is what the run page's heavy-checks section shows.
type Heavy struct {
	Branch string `json:"branch"`
	// Head is the branch's commit on GitHub now. A dispatch runs that commit, not the run's.
	Head      string          `json:"head"`
	Moved     bool            `json:"moved"`
	Workflows []HeavyWorkflow `json:"workflows"`
}

var (
	onLine       = regexp.MustCompile(`^(on|"on"|'on'):\s*(.*)$`)
	topKey       = regexp.MustCompile(`^[A-Za-z"'][^:]*:`)
	triggerKey   = regexp.MustCompile(`^  ([a-z_]+):`)
	nameLine     = regexp.MustCompile(`^name:\s*(.+?)\s*$`)
	publishSigns = regexp.MustCompile(`(?m)^\s*(pages|id-token|packages|contents):\s*write\b|^\s*push:\s*["']?true\b|npm publish|docker push|actions/deploy-pages|peaceiris/actions-gh-pages|npm-publish\.yml`)
)

// workflowOn reads a workflow file's name and the triggers in its top-level `on:` block, in
// block or flow style. The name defaults to the file name without its extension.
func workflowOn(file, body string) (string, map[string]bool) {
	name := strings.TrimSuffix(file, path.Ext(file))
	triggers := map[string]bool{}
	in := false
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimRight(line, "\r")
		if m := nameLine.FindStringSubmatch(line); m != nil {
			name = strings.Trim(m[1], `"'`)
		}
		if m := onLine.FindStringSubmatch(line); m != nil {
			in = true
			// on: [release, workflow_dispatch] or on: release
			for _, t := range strings.FieldsFunc(m[2], func(r rune) bool { return strings.ContainsRune("[], ", r) }) {
				triggers[t] = true
			}
			continue
		}
		if !in {
			continue
		}
		if topKey.MatchString(line) {
			in = false
			continue
		}
		if m := triggerKey.FindStringSubmatch(line); m != nil {
			triggers[m[1]] = true
		}
	}
	return name, triggers
}

// heavyWorkflow reads one workflow file and reports whether it's a release workflow that can be
// dispatched.
func heavyWorkflow(file, body string) (HeavyWorkflow, bool) {
	name, triggers := workflowOn(file, body)
	w := HeavyWorkflow{File: file, Name: name}
	if !triggers["release"] || !triggers["workflow_dispatch"] {
		return w, false
	}
	w.Publishes = publishSigns.MatchString(body)
	return w, true
}

// Heavy lists the release workflows at the run's commit, and where its branch is on GitHub now.
func (q *Queue) Heavy(j Job) (Heavy, error) {
	h := Heavy{Branch: j.Branch}
	if j.Branch == "" {
		return h, errors.New("the run has no branch to dispatch on")
	}
	dir := q.cloneFor(j.Repo, j.Dir)
	out, err := git(dir, "ls-tree", "--name-only", j.SHA, ".github/workflows/")
	if err != nil {
		return h, fmt.Errorf("listing workflows at %s: %s", short(j.SHA), strings.TrimSpace(out))
	}
	for _, p := range strings.Fields(out) {
		if ext := path.Ext(p); ext != ".yml" && ext != ".yaml" {
			continue
		}
		body, err := git(dir, "show", j.SHA+":"+p)
		if err != nil {
			continue
		}
		if w, ok := heavyWorkflow(path.Base(p), body); ok {
			h.Workflows = append(h.Workflows, w)
		}
	}
	if h.Head, err = q.gh.BranchHead(j.Repo, j.Branch); err != nil {
		return h, err
	}
	h.Moved = h.Head != j.SHA
	return h, nil
}

// RunHeavy dispatches the named release workflows on the run's branch. Each name must be one
// Heavy lists, so a request can't start an arbitrary workflow.
func (q *Queue) RunHeavy(j Job, files []string) ([]string, error) {
	h, err := q.Heavy(j)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, w := range h.Workflows {
		known[w.File] = true
	}
	if len(files) == 0 {
		return nil, errors.New("no workflows chosen")
	}
	for _, f := range files {
		if !known[f] {
			return nil, fmt.Errorf("%s isn't a release workflow at %s", f, short(j.SHA))
		}
	}
	var started []string
	for _, f := range files {
		if err := q.gh.Dispatch(j.Repo, f, j.Branch); err != nil {
			return started, fmt.Errorf("%s: %w", f, err)
		}
		started = append(started, f)
	}
	// The run page asks GitHub again on its next view, and the dispatched jobs show up there.
	q.mu.Lock()
	for _, x := range q.jobs {
		if x.ID == j.ID {
			x.Linked = x.Linked.AddDate(0, 0, -1)
		}
	}
	q.mu.Unlock()
	return started, nil
}

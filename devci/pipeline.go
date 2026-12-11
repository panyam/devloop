package devci

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Stage states, in the order a PR moves through them.
const (
	StageNone    = "none"    // not reached yet
	StageWaiting = "waiting" // reached, waiting on someone: an open PR, auto-merge
	StageRunning = "running"
	StageDone    = "done"
	StageFailed  = "failed"
)

// Stage is one step of a PR's way from push to release.
type Stage struct {
	Name  string `json:"name"` // light CI, merge, main run, version, release, heavy
	State string `json:"state"`
	Text  string `json:"text"`
	Link  string `json:"link,omitempty"`
	RunID int    `json:"run_id,omitempty"` // the local run behind the stage, if any
}

// PRPipeline is one PR's stages, plus the nodes it feeds in the repo's DAG.
type PRPipeline struct {
	PR      PRInfo  `json:"pr"`
	Stages  []Stage `json:"stages"`
	MainRun int     `json:"main_run,omitempty"`
	Version string  `json:"version,omitempty"`
	Release string  `json:"release,omitempty"`
}

// RepoPipeline is a repo's PRs in flight and in its newest release, and the DAG they form:
// PRs merge into main runs, main runs land in versions, versions ship in releases.
type RepoPipeline struct {
	Repo  string       `json:"repo"`
	PRs   []PRPipeline `json:"prs"`
	Nodes []DAGNode    `json:"nodes"`
	Edges [][2]string  `json:"edges"` // node IDs, from -> to
	At    time.Time    `json:"at"`
	Err   string       `json:"err,omitempty"`
}

// DAGNode is one box in the repo's DAG. Column 0 holds PRs, 1 main runs, 2 versions, 3 releases.
type DAGNode struct {
	ID     string `json:"id"`
	Column int    `json:"column"`
	Label  string `json:"label"`
	State  string `json:"state"`
	Link   string `json:"link,omitempty"`
}

// pipelineEvery is how long a repo's pipeline is reused before git and GitHub are asked again. Each
// refresh lists the repo's PRs and releases, for every watched repo, so a minute used up a fifth
// of the hourly API limit.
const pipelineEvery = 5 * time.Minute

type pipelineCache struct {
	mu    sync.Mutex
	repos map[string]*RepoPipeline
}

// Pipeline returns the repo's pipeline, worked out at most once a minute.
func (q *Queue) Pipeline(repo string) *RepoPipeline {
	q.pipes.mu.Lock()
	if p := q.pipes.repos[repo]; p != nil && time.Since(p.At) < pipelineEvery {
		q.pipes.mu.Unlock()
		return p
	}
	q.pipes.mu.Unlock()
	p := q.buildPipeline(repo)
	q.pipes.mu.Lock()
	if q.pipes.repos == nil {
		q.pipes.repos = map[string]*RepoPipeline{}
	}
	q.pipes.repos[repo] = p
	q.pipes.mu.Unlock()
	return p
}

// PipelineFor returns the pipeline of the PR whose head or merge commit is sha, if any.
func (q *Queue) PipelineFor(repo, sha string) *PRPipeline {
	for _, pp := range q.Pipeline(repo).PRs {
		if pp.PR.Head == sha || pp.PR.Merge == sha {
			return &pp
		}
	}
	return nil
}

func (q *Queue) buildPipeline(repo string) *RepoPipeline {
	p := &RepoPipeline{Repo: repo, At: time.Now()}
	dir := ""
	for _, w := range q.candidates() {
		if w.Repo == repo {
			dir = w.Dir
		}
	}
	if dir == "" {
		p.Err = "no clone of " + repo + " here"
		return p
	}
	git(dir, "fetch", "-q", "--tags", "origin")
	prs, err := q.gh.PRs(repo)
	if err != nil {
		p.Err = err.Error()
		return p
	}
	rels, err := q.gh.Releases(repo)
	if err != nil {
		p.Err = err.Error()
		return p
	}
	var published []ReleaseInfo // oldest first
	for i := len(rels) - 1; i >= 0; i-- {
		if !rels[i].Draft && tagCommit(dir, rels[i].Tag) != "" {
			published = append(published, rels[i])
		}
	}
	var previous string // the release before the newest
	if n := len(published); n > 1 {
		previous = published[n-2].Tag
	}

	jobs := q.Jobs()
	var mainRuns []Job // runs on the default branch, oldest first
	branch := defaultBranch(dir)
	for i := len(jobs) - 1; i >= 0; i-- {
		j := jobs[i]
		if j.Repo == repo && j.Branch == branch && j.Kind != KindHeavy && j.State != Skipped && j.State != Superseded {
			mainRuns = append(mainRuns, j)
		}
	}

	for _, pr := range prs {
		switch {
		case pr.State == "open":
		case pr.State == "merged" && pr.Merge != "":
			// The current batch, and the newest release's PRs; older releases have their own pages.
			if previous != "" && isAncestor(dir, pr.Merge, previous) {
				continue
			}
		default:
			continue
		}
		p.PRs = append(p.PRs, q.prPipeline(dir, repo, pr, jobs, mainRuns, published))
	}
	p.Nodes, p.Edges = dag(repo, p.PRs, published)
	return p
}

func (q *Queue) prPipeline(dir, repo string, pr PRInfo, jobs, mainRuns []Job, published []ReleaseInfo) PRPipeline {
	pp := PRPipeline{PR: pr}
	light := Stage{Name: "light CI", State: StageNone, Text: "no local run"}
	for _, j := range jobs { // newest first
		if j.Repo == repo && j.SHA == pr.Head && j.Kind == KindPush && j.State != Superseded {
			light = Stage{Name: "light CI", State: jobStage(j.State), Text: fmt.Sprintf("run #%d %s", j.ID, j.State), Link: fmt.Sprintf("/runs/%d", j.ID), RunID: j.ID}
			break
		}
	}
	pp.Stages = append(pp.Stages, light)

	merge := Stage{Name: "merge", Link: pr.URL}
	switch {
	case pr.State == "merged":
		merge.State, merge.Text = StageDone, "merged as "+short(pr.Merge)
	case pr.Auto:
		merge.State, merge.Text = StageWaiting, "auto-merge on"
	default:
		merge.State, merge.Text = StageWaiting, "open"
	}
	pp.Stages = append(pp.Stages, merge)
	if pr.State != "merged" {
		return pp
	}

	main := Stage{Name: "main run", State: StageNone, Text: "waiting for the watcher"}
	for _, j := range mainRuns {
		if j.SHA == pr.Merge || isAncestor(dir, pr.Merge, j.SHA) {
			main = Stage{Name: "main run", State: jobStage(j.State), Text: fmt.Sprintf("run #%d %s", j.ID, j.State), Link: fmt.Sprintf("/runs/%d", j.ID), RunID: j.ID}
			if j.SHA != pr.Merge {
				main.Text = fmt.Sprintf("covered by run #%d, %s", j.ID, j.State)
			}
			pp.MainRun = j.ID
			break
		}
	}
	pp.Stages = append(pp.Stages, main)

	version := Stage{Name: "version", State: StageNone, Text: "not tagged yet"}
	if t := firstVersionContaining(dir, pr.Merge); t != "" {
		version = Stage{Name: "version", State: StageDone, Text: "in " + t}
		pp.Version = t
	}
	pp.Stages = append(pp.Stages, version)

	release := Stage{Name: "release", State: StageNone, Text: "not released yet"}
	for _, r := range published { // oldest first
		if isAncestor(dir, pr.Merge, r.Tag) {
			release = Stage{Name: "release", State: StageDone, Text: "released " + r.Tag, Link: r.URL}
			pp.Release = r.Tag
			break
		}
	}
	pp.Stages = append(pp.Stages, release)

	heavy := Stage{Name: "heavy", State: StageNone, Text: "after the release"}
	if pp.Release != "" {
		heavy = q.heavyStage(dir, repo, pp.Release, jobs)
	}
	pp.Stages = append(pp.Stages, heavy)
	return pp
}

// heavyStage sums up the heavy checks on a release's commit: GitHub's check runs, apart from
// skipped ones and local-ci's own, and any local heavy run.
func (q *Queue) heavyStage(dir, repo, tag string, jobs []Job) Stage {
	st := Stage{Name: "heavy", State: StageNone, Text: "no heavy checks yet"}
	sha := tagCommit(dir, tag)
	info, err := q.gh.Commit(repo, sha)
	if err != nil {
		st.Text = "couldn't read GitHub's checks"
		return st
	}
	var ok, bad, busy []string
	for _, c := range info.Checks {
		if c.State == "skipped" || c.Name == CheckName || c.Name == HeavyCheckName {
			continue
		}
		switch c.State {
		case "success", "neutral":
			ok = append(ok, c.Name)
		case "queued", "in_progress", "pending", "waiting":
			busy = append(busy, c.Name)
		default:
			bad = append(bad, c.Name)
		}
	}
	for _, j := range jobs {
		if j.Repo == repo && j.SHA == sha && j.Kind == KindHeavy {
			switch jobStage(j.State) {
			case StageDone:
				ok = append(ok, "local heavy")
			case StageFailed:
				bad = append(bad, "local heavy")
			case StageRunning:
				busy = append(busy, "local heavy")
			}
			st.Link, st.RunID = fmt.Sprintf("/runs/%d", j.ID), j.ID
			break
		}
	}
	switch {
	case len(bad) > 0:
		st.State, st.Text = StageFailed, "failed: "+strings.Join(bad, ", ")
	case len(busy) > 0:
		st.State, st.Text = StageRunning, fmt.Sprintf("%d running, %d passed", len(busy), len(ok))
	case len(ok) > 0:
		st.State, st.Text = StageDone, fmt.Sprintf("%d passed", len(ok))
	}
	return st
}

// dag builds the repo's DAG from its PRs: PR -> main run -> version -> release.
func dag(repo string, prs []PRPipeline, published []ReleaseInfo) ([]DAGNode, [][2]string) {
	var nodes []DAGNode
	seen := map[string]bool{}
	edgeSeen := map[[2]string]bool{}
	var edges [][2]string
	add := func(n DAGNode) {
		if !seen[n.ID] {
			seen[n.ID] = true
			nodes = append(nodes, n)
		}
	}
	link := func(a, b string) {
		e := [2]string{a, b}
		if a != "" && b != "" && !edgeSeen[e] {
			edgeSeen[e] = true
			edges = append(edges, e)
		}
	}
	urls := map[string]string{}
	for _, r := range published {
		urls[r.Tag] = r.URL
	}
	for _, pp := range prs {
		prID := fmt.Sprintf("pr-%d", pp.PR.Number)
		add(DAGNode{ID: prID, Column: 0, Label: fmt.Sprintf("#%d %s", pp.PR.Number, pp.PR.Title), State: prState(pp), Link: pp.PR.URL})
		from := prID
		if pp.MainRun != 0 {
			id := fmt.Sprintf("run-%d", pp.MainRun)
			add(DAGNode{ID: id, Column: 1, Label: fmt.Sprintf("run #%d", pp.MainRun), State: stageNamed(pp, "main run").State, Link: fmt.Sprintf("/runs/%d", pp.MainRun)})
			link(from, id)
			from = id
		}
		if pp.Version != "" {
			id := "tag-" + pp.Version
			add(DAGNode{ID: id, Column: 2, Label: pp.Version, State: StageDone, Link: "https://github.com/" + repo + "/releases/tag/" + pp.Version})
			link(from, id)
			from = id
		}
		if pp.Release != "" {
			id := "rel-" + pp.Release
			add(DAGNode{ID: id, Column: 3, Label: "release " + pp.Release, State: stageNamed(pp, "heavy").State, Link: urls[pp.Release]})
			link(from, id)
		}
	}
	sort.SliceStable(nodes, func(i, j int) bool { return nodes[i].Column < nodes[j].Column })
	return nodes, edges
}

// prState is a PR node's colour: failed when any stage failed, else its light CI's state. Its
// later stages show in the columns to its right.
func prState(pp PRPipeline) string {
	for _, s := range pp.Stages {
		if s.State == StageFailed {
			return StageFailed
		}
	}
	return pp.Stages[0].State
}

func stageNamed(pp PRPipeline, name string) Stage {
	for _, s := range pp.Stages {
		if s.Name == name {
			return s
		}
	}
	return Stage{State: StageNone}
}

func jobStage(state string) string {
	switch state {
	case Passed:
		return StageDone
	case Failed, Errored:
		return StageFailed
	case Waiting, Queued, Running:
		return StageRunning
	default:
		return StageNone
	}
}

// isAncestor reports whether commit a is in b's history.
func isAncestor(dir, a, b string) bool {
	_, err := git(dir, "merge-base", "--is-ancestor", a, b)
	return err == nil
}

// tagCommit returns the commit a tag points at, empty when the clone doesn't have the tag.
func tagCommit(dir, tag string) string {
	out, err := git(dir, "rev-list", "-n", "1", tag)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// firstVersionContaining returns the lowest version tag whose commit contains sha, preferring
// root tags (v0.8.25) over module tags (storage/v0.8.25).
func firstVersionContaining(dir, sha string) string {
	out, err := git(dir, "tag", "--contains", sha, "--sort=v:refname")
	if err != nil {
		return ""
	}
	var module string
	for _, t := range strings.Fields(out) {
		if !versionTag.MatchString(t) {
			continue
		}
		if !strings.Contains(t, "/") {
			return t
		}
		if module == "" {
			module = t
		}
	}
	return module
}

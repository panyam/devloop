package devci

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// pipelineMarker starts the comment that follows a merged PR through its later stages. It's a
// different comment from local-ci.sh's step table, so neither overwrites the other.
const pipelineMarker = "<!-- local-ci pipeline -->"

type commentState struct {
	mu    sync.Mutex
	last  map[string]string // "repo#pr" -> the body last written, so unchanged ones aren't edited
	since time.Time         // see commentsSince
}

// pipelineComment is a merged PR's comment body: its stages as a Markdown strip.
func (q *Queue) pipelineComment(pp PRPipeline) string {
	var parts []string
	for _, s := range pp.Stages {
		text := s.Name + ": " + s.Text
		link := s.Link
		if s.RunID != 0 {
			// The dashboard answers on this machine only. A run's ci-reports report is on GitHub,
			// where anyone reading the PR can open it.
			link = ""
			if j, ok := q.Job(s.RunID); ok {
				link = reportURL(j.Log)
			}
		}
		if link != "" {
			text = fmt.Sprintf("%s: [%s](%s)", s.Name, s.Text, link)
		}
		parts = append(parts, stageMark(s.State)+" "+text)
	}
	return fmt.Sprintf("%s\n**Pipeline** (local-ci-serve on %s keeps this up to date as stages pass)\n\n%s\n",
		pipelineMarker, q.opts.Host, strings.Join(parts, " → "))
}

// updateComments writes each merged PR's pipeline comment in repo when its text changed. Open
// PRs show their state in their checks, so only merged ones get a comment: those merged since
// the daemon first followed PRs (see commentsSince), and not one already through its release's
// heavy checks.
func (q *Queue) updateComments(repo string) {
	since := q.commentsSince()
	for _, pp := range q.Pipeline(repo).PRs {
		if pp.PR.State != "merged" || pp.PR.MergedAt.Before(since) {
			continue
		}
		body := q.pipelineComment(pp)
		key := fmt.Sprintf("%s#%d", repo, pp.PR.Number)
		q.comments.mu.Lock()
		if q.comments.last == nil {
			q.comments.last = map[string]string{}
		}
		same := q.comments.last[key] == body
		q.comments.mu.Unlock()
		if same {
			continue
		}
		id, current, err := q.gh.FindComment(repo, pp.PR.Number, pipelineMarker)
		if err != nil {
			continue
		}
		if id == 0 && finished(pp) {
			// Already through its release's heavy checks: nothing left to follow, so no new
			// comment on an old PR.
			q.comments.mu.Lock()
			q.comments.last[key] = body
			q.comments.mu.Unlock()
			continue
		}
		if current != body {
			if err := q.gh.PutComment(repo, pp.PR.Number, id, body); err != nil {
				continue
			}
		}
		q.comments.mu.Lock()
		q.comments.last[key] = body
		q.comments.mu.Unlock()
	}
}

// finished reports whether a PR has nothing left to pass: its release's heavy checks are done.
func finished(pp PRPipeline) bool {
	st := stageNamed(pp, "heavy").State
	return st == StageDone || st == StageFailed
}

// commentsSince is when this daemon first followed PRs, saved under its root so a restart keeps
// it. PRs merged before then get no comment.
func (q *Queue) commentsSince() time.Time {
	q.comments.mu.Lock()
	defer q.comments.mu.Unlock()
	if !q.comments.since.IsZero() {
		return q.comments.since
	}
	p := filepath.Join(q.opts.Root, "comments-since")
	if b, err := os.ReadFile(p); err == nil {
		if t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b))); err == nil {
			q.comments.since = t
			return t
		}
	}
	q.comments.since = time.Now().Truncate(time.Second)
	os.MkdirAll(q.opts.Root, 0o755)
	os.WriteFile(p, []byte(q.comments.since.Format(time.RFC3339)+"\n"), 0o644)
	return q.comments.since
}

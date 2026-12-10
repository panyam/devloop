package serve

import (
	"fmt"
	"strings"
	"sync"
)

// pipelineMarker starts the comment that follows a merged PR through its later stages. It's a
// different comment from local-ci.sh's step table, so neither overwrites the other.
const pipelineMarker = "<!-- local-ci pipeline -->"

type commentState struct {
	mu   sync.Mutex
	last map[string]string // "repo#pr" -> the body last written, so unchanged ones aren't edited
}

// pipelineComment is a merged PR's comment body: its stages as a Markdown strip.
func (q *Queue) pipelineComment(pp PRPipeline) string {
	var parts []string
	for _, s := range pp.Stages {
		text := s.Name + ": " + s.Text
		if s.Link != "" {
			link := s.Link
			if strings.HasPrefix(link, "/") {
				link = strings.TrimRight(q.opts.URL, "/") + link
			}
			text = fmt.Sprintf("%s: [%s](%s)", s.Name, s.Text, link)
		}
		parts = append(parts, stageMark(s.State)+" "+text)
	}
	return fmt.Sprintf("%s\n**Pipeline** (local-ci-serve on %s keeps this up to date as stages pass)\n\n%s\n",
		pipelineMarker, q.opts.Host, strings.Join(parts, " → "))
}

// updateComments writes each merged PR's pipeline comment in repo when its text changed. Open
// PRs show their state in their checks, so only merged ones get a comment, and a PR already
// through its release's heavy checks doesn't get a new one.
func (q *Queue) updateComments(repo string) {
	for _, pp := range q.Pipeline(repo).PRs {
		if pp.PR.State != "merged" {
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

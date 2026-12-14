package devci

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// QueueLabel is the label that puts a PR in its repo's merge queue (#122).
const QueueLabel = "queue"

// Batch is one merge-queue run: PRs merged onto Base in order, giving SHA. Main moves to SHA
// only once SHA passes, so main never holds a commit that wasn't tested.
type Batch struct {
	Repo string   `json:"repo"`
	Base string   `json:"base"` // the default branch's head the batch started from
	SHA  string   `json:"sha"`  // Base when every PR was dropped
	PRs  []PRInfo `json:"prs"`  // merged into SHA, in this order
	// Dropped lists the PRs that conflicted with Base or with a PR merged before them. They
	// stay queued for the next batch.
	Dropped []PRInfo `json:"dropped,omitempty"`
}

// buildBatch merges each PR's head onto base in a worktree of dir at wt, in order, with a merge
// commit like GitHub's. A PR that conflicts is left out. It fetches each head from origin's
// refs/pull/<n>/head, which GitHub keeps for forks too. The worktree is removed before it returns;
// the commits stay in dir.
func buildBatch(dir, wt, base string, prs []PRInfo) (Batch, error) {
	b := Batch{Base: base, SHA: base}
	for _, pr := range prs {
		if out, err := git(dir, "fetch", "-q", "origin", fmt.Sprintf("refs/pull/%d/head", pr.Number)); err != nil && !hasCommit(dir, pr.Head) {
			return b, fmt.Errorf("fetching #%d: %s", pr.Number, strings.TrimSpace(out))
		}
		if !hasCommit(dir, pr.Head) {
			return b, fmt.Errorf("#%d's head %s isn't in the clone after a fetch", pr.Number, short(pr.Head))
		}
	}
	os.RemoveAll(wt)
	_, _ = git(dir, "worktree", "prune")
	if out, err := git(dir, "worktree", "add", "-q", "--detach", wt, base); err != nil {
		return b, fmt.Errorf("adding a worktree at %s: %s", short(base), strings.TrimSpace(out))
	}
	defer git(dir, "worktree", "remove", "--force", wt)
	ident := identity(dir)
	for _, pr := range prs {
		msg := fmt.Sprintf("Merge pull request #%d from %s\n\n%s", pr.Number, pr.Branch, pr.Title)
		if _, err := git(wt, append(ident, "merge", "-q", "--no-ff", "-m", msg, pr.Head)...); err != nil {
			_, _ = git(wt, "merge", "--abort")
			b.Dropped = append(b.Dropped, pr)
			continue
		}
		b.PRs = append(b.PRs, pr)
	}
	out, err := git(wt, "rev-parse", "HEAD")
	if err != nil {
		return b, fmt.Errorf("reading the batch's head: %s", strings.TrimSpace(out))
	}
	b.SHA = strings.TrimSpace(out)
	return b, nil
}

// identity returns git -c flags for a committer when dir's git config has none, as on a machine
// with no global identity. Otherwise the merges carry the identity of whoever runs devci.
func identity(dir string) []string {
	if out, err := git(dir, "config", "user.email"); err == nil && strings.TrimSpace(out) != "" {
		return nil
	}
	return []string{"-c", "user.name=devci", "-c", "user.email=devci@localhost"}
}

// KindBatch runs the commit's scripts/local-ci on a merge-queue batch, as a main job does, in a
// repo whose CI_MODE is local.
const KindBatch = "batch"

// noChecksAfter is how long a github-mode batch may go without a single check before the queue
// gives up on it: the repo's workflows likely don't run on mq/** pushes.
const noChecksAfter = 10 * time.Minute

// batchPrefix names the branches batches are pushed to. devci owns them.
const batchPrefix = "mq/batch-"

// mqState is each repo's merge queue: the batch in flight, and the halves of a failed batch
// still to test.
type mqState struct {
	mu    sync.Mutex
	repos map[string]*repoQueue
}

type repoQueue struct {
	mu      sync.Mutex // held for a whole step, and by readers
	Batch   *Batch     `json:"batch,omitempty"`
	Branch  string     `json:"branch,omitempty"` // the batch's mq/batch-<sha> branch
	Mode    string     `json:"mode,omitempty"`   // CI_MODE when the batch started
	Job     int        `json:"job,omitempty"`    // the batch's run here, in local mode
	Started time.Time  `json:"started,omitzero"`
	// Pending holds PR numbers still to test after a failed batch split, first half first.
	Pending [][]int `json:"pending,omitempty"`
	// Told maps a PR to the head it was last told about, so a conflict comment isn't repeated.
	Told map[int]string `json:"-"`
	// Last says what the queue did last, for the dashboard.
	Last string `json:"last,omitempty"`
}

func (q *Queue) repoQueue(repo string) *repoQueue {
	q.mq.mu.Lock()
	defer q.mq.mu.Unlock()
	if q.mq.repos == nil {
		q.mq.repos = map[string]*repoQueue{}
	}
	rq := q.mq.repos[repo]
	if rq == nil {
		rq = &repoQueue{Told: map[int]string{}}
		q.mq.repos[repo] = rq
	}
	return rq
}

// stepQueue moves repo's merge queue on by one step: it checks the batch in flight, or starts
// the next one. The watcher calls it on every scan of a repo with CI_QUEUE=on.
func (q *Queue) stepQueue(repo, dir, branch, mode string, max int) {
	rq := q.repoQueue(repo)
	rq.mu.Lock()
	defer rq.mu.Unlock()
	if rq.Batch != nil {
		q.checkBatch(rq, repo, dir, branch)
		return
	}
	queued, err := q.gh.QueuedPRs(repo, QueueLabel)
	if err != nil {
		rq.Last = "couldn't list queued PRs: " + err.Error()
		return
	}
	prs := nextBatch(rq, queued, max)
	if len(prs) == 0 {
		return
	}
	head, err := q.refresh(repo, dir, branch)
	if err != nil {
		rq.Last = "couldn't fetch " + branch + ": " + err.Error()
		return
	}
	unlock := q.lockRepo(repo)
	b, err := buildBatch(dir, filepath.Join(q.opts.Root, "wt", strings.ReplaceAll(repo, "/", "_"), "batch"), head, prs)
	unlock()
	if err != nil {
		rq.Last = "couldn't build a batch: " + err.Error()
		return
	}
	b.Repo = repo
	for _, pr := range b.Dropped {
		if rq.Told[pr.Number] != pr.Head {
			rq.Told[pr.Number] = pr.Head
			q.gh.PutComment(repo, pr.Number, 0, fmt.Sprintf("The merge queue left this PR out: %s doesn't merge cleanly onto %s at %s together with the PRs ahead of it in the queue. It stays queued; merge %s into it to fix the conflict.", short(pr.Head), branch, short(head), branch))
		}
	}
	if len(b.PRs) == 0 {
		rq.Last = "every queued PR conflicts"
		return
	}
	name := batchPrefix + short(b.SHA)
	if out, err := git(dir, "push", "-q", "--force", "origin", b.SHA+":refs/heads/"+name); err != nil {
		rq.Last = "couldn't push " + name + ": " + strings.TrimSpace(out)
		return
	}
	rq.Batch, rq.Branch, rq.Mode, rq.Started, rq.Job = &b, name, mode, time.Now(), 0
	rq.Last = fmt.Sprintf("testing %s: %s", name, prList(b.PRs))
	if mode == "local" {
		rq.Job = q.add(Request{Dir: dir, Repo: repo, SHA: b.SHA, Branch: name, Kind: KindBatch}).ID
	}
}

// nextBatch picks the PRs for the next batch: the first pending half of a failed batch, keeping
// only PRs still queued with an unchanged head, or else the first max queued PRs.
func nextBatch(rq *repoQueue, queued []PRInfo, max int) []PRInfo {
	byNumber := map[int]PRInfo{}
	for _, pr := range queued {
		byNumber[pr.Number] = pr
	}
	for len(rq.Pending) > 0 {
		half := rq.Pending[0]
		rq.Pending = rq.Pending[1:]
		var prs []PRInfo
		for _, n := range half {
			if pr, ok := byNumber[n]; ok {
				prs = append(prs, pr)
			}
		}
		if len(prs) > 0 {
			return prs
		}
	}
	if len(queued) > max {
		queued = queued[:max]
	}
	return queued
}

// checkBatch reads the batch's result. A pass lands it, a failure splits it, and anything that
// makes the result meaningless (a PR pushed to, main moved) puts its PRs back at the front.
func (q *Queue) checkBatch(rq *repoQueue, repo, dir, branch string) {
	b := rq.Batch
	var passed bool
	var where string
	if rq.Mode == "local" {
		j, ok := q.Job(rq.Job)
		if !ok || !j.Done() {
			return
		}
		where = q.runURL(&j)
		switch j.State {
		case Passed:
			passed = true
		case Failed:
		default: // errored or superseded: the PRs didn't fail, so test them again
			q.retryBatch(rq, repo, dir, fmt.Sprintf("run #%d %s", j.ID, j.State))
			return
		}
	} else {
		info, err := q.gh.Commit(repo, b.SHA)
		if err != nil {
			return
		}
		required, err := q.gh.RequiredChecks(repo, branch)
		if err != nil {
			return
		}
		done, ok := batchVerdict(info.Checks, required)
		if !done {
			if len(info.Checks) == 0 && time.Since(rq.Started) > noChecksAfter {
				for _, pr := range b.PRs {
					q.gh.RemoveLabel(repo, pr.Number, QueueLabel)
					q.gh.PutComment(repo, pr.Number, 0, fmt.Sprintf("The merge queue took this PR out: no check ran on %s in %s. Does the repo's CI run on pushes to %s*? Label it %s again once it does.", rq.Branch, noChecksAfter, batchPrefix, QueueLabel))
				}
				q.endBatch(rq, dir, "no checks ran on "+rq.Branch)
			}
			return
		}
		passed, where = ok, "https://github.com/"+repo+"/commit/"+b.SHA
	}
	if !passed {
		q.splitBatch(rq, repo, dir, where)
		return
	}
	q.landBatch(rq, repo, dir, branch)
}

// batchVerdict reads a github-mode batch's checks. It's done once every required check has
// finished, or every check when none is required, and passed when none of those failed.
func batchVerdict(checks []Check, required []string) (done, passed bool) {
	state := map[string]string{}
	for _, c := range checks {
		state[c.Name] = c.State
	}
	names := required
	if len(names) == 0 {
		if len(checks) == 0 {
			return false, false
		}
		for _, c := range checks {
			names = append(names, c.Name)
		}
	}
	passed = true
	for _, n := range names {
		switch state[n] {
		case "success", "skipped", "neutral":
		case "failure", "cancelled", "timed_out", "action_required", "error", "startup_failure", "stale":
			passed = false
		default:
			return false, false
		}
	}
	return true, passed
}

// landBatch fast-forwards branch to the batch's commit, after checking that each PR still has
// the head the batch tested and that branch hasn't moved. GitHub marks each PR merged once its
// head is in branch.
func (q *Queue) landBatch(rq *repoQueue, repo, dir, branch string) {
	b := rq.Batch
	queued, err := q.gh.QueuedPRs(repo, QueueLabel)
	if err != nil {
		return
	}
	heads := map[int]string{}
	for _, pr := range queued {
		heads[pr.Number] = pr.Head
	}
	for _, pr := range b.PRs {
		if heads[pr.Number] != pr.Head {
			q.retryBatch(rq, repo, dir, fmt.Sprintf("#%d changed or left the queue while %s ran", pr.Number, rq.Branch))
			return
		}
	}
	head, err := q.refresh(repo, dir, branch)
	if err != nil {
		return
	}
	if head != b.Base {
		q.retryBatch(rq, repo, dir, fmt.Sprintf("%s moved to %s while %s ran", branch, short(head), rq.Branch))
		return
	}
	if out, err := git(dir, "push", "-q", "origin", b.SHA+":refs/heads/"+branch); err != nil {
		q.retryBatch(rq, repo, dir, "couldn't push to "+branch+": "+strings.TrimSpace(out))
		return
	}
	for _, pr := range b.PRs {
		q.gh.PutComment(repo, pr.Number, 0, fmt.Sprintf("Merged by the merge queue in %s, tested as %s with %s.", short(b.SHA), rq.Branch, prList(b.PRs)))
	}
	if rq.Mode == "local" {
		q.tagBatch(repo, rq.Job, branch)
	}
	q.endBatch(rq, dir, fmt.Sprintf("landed %s on %s: %s", short(b.SHA), branch, prList(b.PRs)))
}

// splitBatch handles a failed batch. One PR is the cause: it leaves the queue with a comment.
// More are split in half, and the halves are tested first, one after the other.
func (q *Queue) splitBatch(rq *repoQueue, repo, dir, where string) {
	b := rq.Batch
	if len(b.PRs) == 1 {
		pr := b.PRs[0]
		q.gh.RemoveLabel(repo, pr.Number, QueueLabel)
		q.gh.PutComment(repo, pr.Number, 0, fmt.Sprintf("The merge queue took this PR out: CI failed on %s, which is this PR merged onto %s. Results: %s", rq.Branch, short(b.Base), where))
		q.endBatch(rq, dir, fmt.Sprintf("#%d failed alone and left the queue", pr.Number))
		return
	}
	mid := len(b.PRs) / 2
	rq.Pending = append([][]int{numbers(b.PRs[:mid]), numbers(b.PRs[mid:])}, rq.Pending...)
	q.endBatch(rq, dir, fmt.Sprintf("%s failed; testing %s, then %s", rq.Branch, prList(b.PRs[:mid]), prList(b.PRs[mid:])))
}

// retryBatch drops the batch without blaming its PRs, which go first in the next one.
func (q *Queue) retryBatch(rq *repoQueue, repo, dir, why string) {
	rq.Pending = append([][]int{numbers(rq.Batch.PRs)}, rq.Pending...)
	q.endBatch(rq, dir, "trying again: "+why)
}

func (q *Queue) endBatch(rq *repoQueue, dir, last string) {
	git(dir, "push", "-q", "origin", "--delete", rq.Branch)
	rq.Batch, rq.Branch, rq.Job, rq.Last = nil, "", 0, last
}

// tagBatch runs make tag-next for a landed local-mode batch, as the watcher would for a main run.
// The watcher skips the batch's commit, since its batch run already passed.
func (q *Queue) tagBatch(repo string, id int, branch string) {
	j, ok := q.Job(id)
	if !ok {
		return
	}
	j.Branch = branch
	q.wg.Add(1)
	go func() {
		defer q.wg.Done()
		res := q.tagNextResult(q.ctx(), &j)
		q.mu.Lock()
		for _, o := range q.jobs {
			if o.ID == id {
				o.Tagged = &res
			}
		}
		q.saveLocked()
		q.mu.Unlock()
	}()
}

func numbers(prs []PRInfo) []int {
	out := make([]int, len(prs))
	for i, pr := range prs {
		out[i] = pr.Number
	}
	return out
}

func prList(prs []PRInfo) string {
	s := make([]string, len(prs))
	for i, pr := range prs {
		s[i] = fmt.Sprintf("#%d", pr.Number)
	}
	return strings.Join(s, ", ")
}

// QueueView is one repo's merge queue as the dashboard shows it.
type QueueView struct {
	Repo    string    `json:"repo"`
	Branch  string    `json:"branch,omitempty"` // the batch in flight, empty when idle
	PRs     string    `json:"prs,omitempty"`    // its PRs, "#1, #2"
	Job     int       `json:"job,omitempty"`    // its run here, in local mode
	Started time.Time `json:"started,omitzero"`
	Next    []string  `json:"next,omitempty"` // the halves of a failed batch still to test
	Last    string    `json:"last,omitempty"`
}

// Queues returns each repo's merge queue that has done something since the daemon started,
// sorted by repo.
func (q *Queue) Queues() []QueueView {
	q.mq.mu.Lock()
	repos := make(map[string]*repoQueue, len(q.mq.repos))
	for k, v := range q.mq.repos {
		repos[k] = v
	}
	q.mq.mu.Unlock()
	var out []QueueView
	for repo, rq := range repos {
		rq.mu.Lock()
		v := QueueView{Repo: repo, Branch: rq.Branch, Job: rq.Job, Started: rq.Started, Last: rq.Last}
		if rq.Batch != nil {
			v.PRs = prList(rq.Batch.PRs)
		}
		for _, half := range rq.Pending {
			s := make([]string, len(half))
			for i, n := range half {
				s[i] = fmt.Sprintf("#%d", n)
			}
			v.Next = append(v.Next, strings.Join(s, ", "))
		}
		rq.mu.Unlock()
		if v.Branch != "" || v.Last != "" || len(v.Next) > 0 {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Repo < out[j].Repo })
	return out
}

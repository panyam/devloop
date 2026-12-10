package devci

import (
	"regexp"
	"strconv"
	"strings"
)

// Release is what a release commit's run page shows: the PRs and direct commits since the
// previous release, which this release ships and its heavy checks cover together.
type Release struct {
	Tag  string      `json:"tag"`
	Prev string      `json:"prev,omitempty"` // empty for a first release
	PRs  []ReleasePR `json:"prs"`
	// Direct are commits pushed straight to the branch, such as the release commit itself.
	Direct []string `json:"direct"`
}

// ReleasePR is one PR merged since the previous release, with the local run of its head.
type ReleasePR struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Head   string `json:"head"`
	RunID  int    `json:"run_id,omitempty"`
	State  string `json:"state,omitempty"`
}

// releaseLimit bounds a first release's history.
const releaseLimit = 200

var (
	mergeSubject  = regexp.MustCompile(`^Merge pull request #(\d+) from `)
	squashSubject = regexp.MustCompile(`\(#(\d+)\)$`)
)

// Release reads the release at the job's commit from the clone, or returns nil when no tag
// points at it. It walks the first-parent history back to the previous tag with the same prefix.
// A merge commit names its PR in its subject and its PR's title in its body; its second parent
// is the PR's head. A squash merge names its PR as "(#N)" at the end of its subject.
func (q *Queue) Release(j Job) *Release {
	dir := q.cloneFor(j.Repo, j.Dir)
	tags := tagsAt(dir, j.SHA)
	if len(tags) == 0 {
		return nil
	}
	tag := tags[0]
	for _, t := range tags {
		if !strings.Contains(t, "/") {
			tag = t // goapplib tags v0.8.25 and storage/v0.8.25 together; prefer the root one
			break
		}
	}
	r := &Release{Tag: tag}
	prefix := tag[:strings.LastIndex(tag, "/")+1]
	args := []string{"describe", "--tags", "--abbrev=0", "--match", prefix + "v[0-9]*"}
	if !strings.Contains(tag[len(prefix):], "-") {
		args = append(args, "--exclude", prefix+"*-*")
	}
	if out, err := git(dir, append(args, j.SHA+"^")...); err == nil {
		r.Prev = strings.TrimSpace(out)
	}
	rng := []string{"log", "--first-parent", "--format=%H%x1f%P%x1f%s%x1f%b%x1e"}
	if r.Prev != "" {
		rng = append(rng, r.Prev+".."+j.SHA)
	} else {
		rng = append(rng, "-n", strconv.Itoa(releaseLimit), j.SHA)
	}
	out, err := git(dir, rng...)
	if err != nil {
		return r
	}
	runs := q.runsBySHA(j.Repo)
	for _, rec := range strings.Split(out, "\x1e") {
		f := strings.Split(strings.TrimLeft(rec, "\n"), "\x1f")
		if len(f) < 4 {
			continue
		}
		sha, parents, subject, body := f[0], strings.Fields(f[1]), f[2], strings.TrimSpace(f[3])
		if m := mergeSubject.FindStringSubmatch(subject); m != nil && len(parents) == 2 {
			n, _ := strconv.Atoi(m[1])
			title, _, _ := strings.Cut(body, "\n")
			pr := ReleasePR{Number: n, Title: title, Head: parents[1]}
			if run, ok := runs[pr.Head]; ok {
				pr.RunID, pr.State = run.ID, run.State
			}
			r.PRs = append(r.PRs, pr)
			continue
		}
		if m := squashSubject.FindStringSubmatch(subject); m != nil {
			n, _ := strconv.Atoi(m[1])
			pr := ReleasePR{Number: n, Title: strings.TrimSpace(squashSubject.ReplaceAllString(subject, "")), Head: sha}
			if run, ok := runs[sha]; ok {
				pr.RunID, pr.State = run.ID, run.State
			}
			r.PRs = append(r.PRs, pr)
			continue
		}
		r.Direct = append(r.Direct, short(sha)+" "+subject)
	}
	return r
}

// runsBySHA maps each of the repo's commits to its newest run.
func (q *Queue) runsBySHA(repo string) map[string]Job {
	m := map[string]Job{}
	for _, j := range q.Jobs() { // newest first
		if _, seen := m[j.SHA]; !seen && j.Repo == repo {
			m[j.SHA] = j
		}
	}
	return m
}

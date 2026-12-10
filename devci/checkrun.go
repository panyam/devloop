package serve

import (
	"bufio"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// CheckName is the check run each local run posts, beside the ci/local status. A heavy run's is
// HeavyCheckName.
const (
	CheckName      = "local-ci"
	HeavyCheckName = "local-ci heavy"
)

func checkNameOf(j *Job) string {
	if j.Kind == KindHeavy {
		return HeavyCheckName
	}
	return CheckName
}

func targetOf(j Job) string {
	if j.Kind == KindHeavy {
		return "ci-heavy"
	}
	return "ci"
}

// CheckOutput is a check run's output: GitHub shows Title, Summary and Text in the PR's Checks
// tab, and draws Annotations in the diff.
type CheckOutput struct {
	Title       string       `json:"title"`
	Summary     string       `json:"summary"`
	Text        string       `json:"text,omitempty"`
	Annotations []Annotation `json:"annotations,omitempty"`
}

// Annotation is one finding at a line of a file at the run's commit.
type Annotation struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Level     string `json:"annotation_level"` // failure, warning or notice
	Title     string `json:"title,omitempty"`
	Message   string `json:"message"`
}

// GitHub's limits: 65,535 characters per text field, 50 annotations per request.
const (
	maxCheckText    = 60000
	maxAnnotations  = 50
	tailLinesPerLog = 40
)

var (
	// path:line[:col]: message, as go vet, staticcheck, gofmt -l users and tsc print.
	fileLine = regexp.MustCompile(`^\s*(?:\./)?([\w.\-/]+\.[A-Za-z]+)[:(](\d+)(?:[:,]\d+)?\)?:?\s+(.+)$`)
	// "    foo_test.go:42: message", as a failing Go test prints, relative to its package.
	goTestLine = regexp.MustCompile(`^\s+([\w.\-]+_test\.go):(\d+): (.+)$`)
	reportLine = regexp.MustCompile(`local-ci: report at (\S+)`)
)

// checkOutput builds a finished job's check-run output. dir is a clone that has the job's
// commit, used to keep annotations to files that exist there.
func checkOutput(j Job, dir string) CheckOutput {
	steps := Steps(j)
	passed, failed := countSteps(steps)
	var out CheckOutput
	switch j.State {
	case Passed:
		out.Title = fmt.Sprintf("make %s passed: %d %s", targetOf(j), passed, plural(passed, "step"))
	case Failed:
		out.Title = fmt.Sprintf("make %s failed: %d of %d steps", targetOf(j), failed, passed+failed)
	default:
		out.Title = "local-ci " + j.State
	}
	if len(steps) == 0 {
		out.Title = "make " + targetOf(j) + " " + j.State
	}

	var sum strings.Builder
	fmt.Fprintf(&sum, "Run #%d of `make %s` at `%s`", j.ID, targetOf(j), short(j.SHA))
	if !j.Started.IsZero() && !j.Finished.IsZero() {
		fmt.Fprintf(&sum, ", %s", j.Finished.Sub(j.Started).Round(1e9))
	}
	sum.WriteString(".")
	if url := reportURL(j.Log); url != "" {
		fmt.Fprintf(&sum, " [Report](%s).", url)
	}
	if j.Err != "" {
		fmt.Fprintf(&sum, "\n\n%s", j.Err)
	}
	if len(steps) > 0 {
		sum.WriteString("\n\n| Step | Result | Details |\n|-|-|-|\n")
		for _, s := range steps {
			res := "pass"
			if !s.Passed {
				res = "**FAIL**"
			}
			fmt.Fprintf(&sum, "| %s | %s | %s |\n", s.Name, res, strings.ReplaceAll(s.Details, "|", `\|`))
		}
	}
	out.Summary = sum.String()

	var text strings.Builder
	files := newFileIndex(dir, j.SHA)
	for _, s := range steps {
		if s.Passed {
			continue
		}
		logPath := j.Log
		if s.Log != "" {
			logPath = filepath.Join(j.Artifacts, s.Log)
		}
		lines := readLines(logPath)
		if s.Log != "" && len(lines) > 0 {
			tail := lines[max(0, len(lines)-tailLinesPerLog):]
			fmt.Fprintf(&text, "### %s\n\n```text\n%s\n```\n\n", s.Name, strings.Join(tail, "\n"))
		}
		out.Annotations = append(out.Annotations, annotate(lines, s.Name, files)...)
	}
	out.Annotations = dedupe(out.Annotations)
	if len(out.Annotations) > maxAnnotations {
		fmt.Fprintf(&text, "%d more findings aren't shown as annotations.\n", len(out.Annotations)-maxAnnotations)
		out.Annotations = out.Annotations[:maxAnnotations]
	}
	out.Text = text.String()
	if len(out.Text) > maxCheckText {
		out.Text = out.Text[:maxCheckText] + "\n\n(cut to fit GitHub's limit)"
	}
	return out
}

// annotate finds file:line findings in a step's log that point at files at the run's commit.
func annotate(lines []string, step string, files *fileIndex) []Annotation {
	var out []Annotation
	seen := map[string]bool{}
	add := func(p string, line int, msg string) {
		key := p + ":" + strconv.Itoa(line) + ":" + msg
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, Annotation{Path: p, StartLine: line, EndLine: line, Level: "failure", Title: step, Message: strings.TrimSpace(msg)})
	}
	for _, l := range lines {
		if m := goTestLine.FindStringSubmatch(l); m != nil {
			if p, ok := files.unique(m[1]); ok {
				n, _ := strconv.Atoi(m[2])
				add(p, n, m[3])
			}
			continue
		}
		if m := fileLine.FindStringSubmatch(l); m != nil && files.has(m[1]) {
			n, _ := strconv.Atoi(m[2])
			add(m[1], n, m[3])
		}
	}
	return out
}

// fileIndex is the list of files at a commit, from git ls-tree.
type fileIndex struct {
	paths  map[string]bool
	byBase map[string][]string
}

func newFileIndex(dir, sha string) *fileIndex {
	idx := &fileIndex{paths: map[string]bool{}, byBase: map[string][]string{}}
	out, err := git(dir, "ls-tree", "-r", "--name-only", sha)
	if err != nil {
		return idx
	}
	for _, p := range strings.Split(strings.TrimSpace(out), "\n") {
		if p == "" {
			continue
		}
		idx.paths[p] = true
		idx.byBase[path.Base(p)] = append(idx.byBase[path.Base(p)], p)
	}
	return idx
}

func (f *fileIndex) has(p string) bool { return f.paths[p] }

// unique resolves a bare file name, as go test prints it, when one file in the repo has it.
func (f *fileIndex) unique(base string) (string, bool) {
	if ps := f.byBase[base]; len(ps) == 1 {
		return ps[0], true
	}
	return "", false
}

func readLines(p string) []string {
	fh, err := os.Open(p)
	if err != nil {
		return nil
	}
	defer fh.Close()
	var out []string
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		out = append(out, strings.TrimRight(sc.Text(), "\r"))
	}
	return out
}

// reportURL finds the ci-reports link local-ci.sh printed in the run's log.
func reportURL(log string) string {
	for _, l := range readLines(log) {
		if m := reportLine.FindStringSubmatch(l); m != nil {
			return m[1]
		}
	}
	return ""
}

// dedupe drops repeated findings, as when two failed steps without logs of their own both scan
// the run's log.
func dedupe(as []Annotation) []Annotation {
	seen := map[string]bool{}
	var out []Annotation
	for _, a := range as {
		key := a.Path + ":" + strconv.Itoa(a.StartLine) + ":" + a.Message
		if !seen[key] {
			seen[key] = true
			out = append(out, a)
		}
	}
	return out
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

// conclusion maps a finished job's state to a check run's conclusion.
func conclusion(state string) string {
	switch state {
	case Passed:
		return "success"
	case Superseded:
		return "cancelled"
	case Skipped:
		return "neutral"
	default:
		return "failure"
	}
}

// startCheck creates the job's in-progress check run, when an App is set.
func (q *Queue) startCheck(j *Job) {
	app := q.App()
	if app == nil {
		return
	}
	var cr struct {
		ID int64 `json:"id"`
	}
	err := app.Do(j.Repo, "POST", "/repos/"+j.Repo+"/check-runs", map[string]any{
		"name": checkNameOf(j), "head_sha": j.SHA, "status": "in_progress",
		"started_at": time.Now().UTC().Format(time.RFC3339), "details_url": q.runURL(j),
		"output": map[string]string{"title": "make " + targetOf(*j) + " running on " + q.opts.Host, "summary": "Run #" + strconv.Itoa(j.ID) + " is running."},
	}, &cr)
	q.mu.Lock()
	defer q.mu.Unlock()
	if err != nil {
		j.CheckErr = err.Error()
		return
	}
	j.CheckRun = cr.ID
	q.saveLocked()
}

// finishCheck completes the job's check run with its conclusion and output. A job that never
// started one, such as a skipped version commit, gets one created already completed.
func (q *Queue) finishCheck(j *Job) {
	app := q.App()
	if app == nil {
		return
	}
	q.mu.Lock()
	job := *j
	q.mu.Unlock()
	body := map[string]any{
		"name": checkNameOf(&job), "status": "completed", "conclusion": conclusion(job.State),
		"completed_at": time.Now().UTC().Format(time.RFC3339), "details_url": q.runURL(&job),
		"output": checkOutput(job, q.cloneFor(job.Repo, job.Dir)),
	}
	var err error
	if job.CheckRun != 0 {
		err = app.Do(job.Repo, "PATCH", fmt.Sprintf("/repos/%s/check-runs/%d", job.Repo, job.CheckRun), body, nil)
	} else {
		body["head_sha"] = job.SHA
		err = app.Do(job.Repo, "POST", "/repos/"+job.Repo+"/check-runs", body, nil)
	}
	if err != nil {
		q.mu.Lock()
		j.CheckErr = err.Error()
		q.saveLocked()
		q.mu.Unlock()
	}
}

func (q *Queue) runURL(j *Job) string {
	return strings.TrimRight(q.opts.URL, "/") + "/runs/" + strconv.Itoa(j.ID)
}

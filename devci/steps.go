package devci

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Step is one `ci: <step> pass|FAIL, <details>` line a repo's ci.sh printed, the same lines
// local-ci.sh puts in its report's step table.
type Step struct {
	Name    string `json:"name"`
	Passed  bool   `json:"passed"`
	Details string `json:"details,omitempty"`
	// Log is the step's own log in the run's artifacts folder, <name>.log, when ci.sh wrote one.
	Log string `json:"log,omitempty"`
	// Duration is the leading duration of Details, such as 137s or 1m12s, or "" when Details
	// doesn't start with one.
	Duration string `json:"duration,omitempty"`
	// Running is true for a step with a `ci: <step> start` line and no result yet, in a job
	// still running. In a finished job such a step failed, with Details "did not finish".
	Running bool `json:"running,omitempty"`
	// Started and Ended are when the daemon saw the step's start and result lines, from the
	// log's .times sidecar. Runs from before the sidecar, and steps with no start line, lack them.
	Started time.Time `json:"started,omitzero"`
	Ended   time.Time `json:"ended,omitzero"`
	// MedianMS is the step's median time over its repo's recent runs where it passed, and
	// MedianOf how many runs that covers (see History.Median). Steps fills neither.
	MedianMS int64 `json:"median_ms,omitempty"`
	MedianOf int   `json:"median_of,omitempty"`
}

var leadingDuration = regexp.MustCompile(`^(?:\d+(?:\.\d+)?ms|(?:\d+h)?(?:\d+m)?(?:\d+(?:\.\d+)?s)?)\b`)

var (
	stepLine  = regexp.MustCompile(`^ci: ([^ ,]+) (pass|PASS|fail|FAIL)[,:]? ?(.*)$`)
	startLine = regexp.MustCompile(`^ci: ([^ ,]+) start$`)
)

// Steps reads the job's steps from its log, in the order they started, or finished for a ci.sh
// that prints no start lines. A step printed twice, as when a ci.sh reports a failure on stdout
// and stderr, counts once, with its last line. A step with a start line and no result is
// running while the job runs, and failed once the job is done.
func Steps(j Job) []Step {
	f, err := os.Open(j.Log)
	if err != nil {
		return nil
	}
	defer f.Close()
	var steps []Step
	at := map[string]int{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if m := startLine.FindStringSubmatch(line); m != nil {
			if _, ok := at[m[1]]; !ok {
				at[m[1]] = len(steps)
				steps = append(steps, Step{Name: m[1], Running: true})
			}
			continue
		}
		m := stepLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		s := Step{Name: m[1], Passed: strings.EqualFold(m[2], "pass"), Details: m[3], Duration: leadingDuration.FindString(m[3])}
		if i, ok := at[s.Name]; ok {
			steps[i] = s
			continue
		}
		at[s.Name] = len(steps)
		steps = append(steps, s)
	}
	started, ended := stepTimes(j.Log)
	for i := range steps {
		steps[i].Started, steps[i].Ended = started[steps[i].Name], ended[steps[i].Name]
		if steps[i].Running && j.Done() {
			steps[i].Running, steps[i].Details = false, "did not finish"
		}
		if j.Artifacts != "" {
			if _, err := os.Stat(filepath.Join(j.Artifacts, steps[i].Name+".log")); err == nil {
				steps[i].Log = steps[i].Name + ".log"
			}
		}
	}
	return steps
}

// stepTimes reads the log's .times sidecar: when each step's start line and its last result line
// appeared. A missing sidecar gives empty maps.
func stepTimes(log string) (started, ended map[string]time.Time) {
	started, ended = map[string]time.Time{}, map[string]time.Time{}
	b, err := os.ReadFile(timesPath(log))
	if err != nil {
		return started, ended
	}
	for _, l := range strings.Split(string(b), "\n") {
		ms, line, ok := strings.Cut(l, " ")
		n, err := strconv.ParseInt(ms, 10, 64)
		if !ok || err != nil {
			continue
		}
		if m := startLine.FindStringSubmatch(line); m != nil {
			if _, seen := started[m[1]]; !seen {
				started[m[1]] = time.UnixMilli(n)
			}
		} else if m := stepLine.FindStringSubmatch(line); m != nil {
			ended[m[1]] = time.UnixMilli(n)
		}
	}
	return started, ended
}

// countSteps returns how many steps passed and failed. A running step counts as neither.
func countSteps(steps []Step) (passed, failed int) {
	for _, s := range steps {
		if s.Running {
			continue
		}
		if s.Passed {
			passed++
		} else {
			failed++
		}
	}
	return passed, failed
}

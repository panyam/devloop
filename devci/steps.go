package devci

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strings"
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
}

var leadingDuration = regexp.MustCompile(`^(?:\d+(?:\.\d+)?ms|(?:\d+h)?(?:\d+m)?(?:\d+(?:\.\d+)?s)?)\b`)

var stepLine = regexp.MustCompile(`^ci: ([^ ,]+) (pass|PASS|fail|FAIL)[,:]? ?(.*)$`)

// Steps reads the job's steps from its log, in the order they finished. A step printed twice,
// as when a ci.sh reports a failure on stdout and stderr, counts once, with its last line.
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
		m := stepLine.FindStringSubmatch(strings.TrimRight(sc.Text(), "\r"))
		if m == nil {
			continue
		}
		s := Step{Name: m[1], Passed: strings.EqualFold(m[2], "pass"), Details: m[3], Duration: leadingDuration.FindString(m[3])}
		if j.Artifacts != "" {
			if _, err := os.Stat(filepath.Join(j.Artifacts, s.Name+".log")); err == nil {
				s.Log = s.Name + ".log"
			}
		}
		if i, ok := at[s.Name]; ok {
			steps[i] = s
			continue
		}
		at[s.Name] = len(steps)
		steps = append(steps, s)
	}
	return steps
}

// countSteps returns how many steps passed and failed.
func countSteps(steps []Step) (passed, failed int) {
	for _, s := range steps {
		if s.Passed {
			passed++
		} else {
			failed++
		}
	}
	return passed, failed
}

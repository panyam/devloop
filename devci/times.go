package devci

import (
	"bufio"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

// timesPath is the sidecar of a run's log that holds when each ci: line appeared, one
// "<unix ms> <line>" per line.
func timesPath(log string) string { return strings.TrimSuffix(log, ".log") + ".times" }

var stampedLine = regexp.MustCompile(`^ci: [^ ,]+ (start|pass|PASS|fail|FAIL)\b`)

// stampSteps reads the run's log as the runner writes it, every 100ms, and writes the time it
// first saw each ci: line to the sidecar. The runner writes the log itself, so the times are
// within 100ms of when it printed them. Closing stop makes it read the rest and return; the
// returned channel closes once it has.
func stampSteps(log string, stop <-chan struct{}) <-chan struct{} {
	out := make(chan struct{})
	go func() {
		defer close(out)
		in, err := os.Open(log)
		if err != nil {
			return
		}
		defer in.Close()
		times, err := os.Create(timesPath(log))
		if err != nil {
			return
		}
		defer times.Close()
		rd := bufio.NewReader(in)
		partial := ""
		read := func() {
			now := time.Now().UnixMilli()
			for {
				s, err := rd.ReadString('\n')
				partial += s
				if err != nil {
					return
				}
				line := strings.TrimRight(partial, "\r\n")
				partial = ""
				if stampedLine.MatchString(line) {
					fmt.Fprintf(times, "%d %s\n", now, line)
				}
			}
		}
		for {
			select {
			case <-stop:
				read()
				return
			case <-time.After(100 * time.Millisecond):
				read()
			}
		}
	}()
	return out
}

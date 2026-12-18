package agent

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	pb "github.com/panyam/devloop/gen/go/devloop/v1"
)

// A chmod-only event changes no contents. macOS raises one when a watched binary is run or a
// watched source is read, so a rule that restarted on it would restart itself each time it ran
// (panyam/devloop#126).
func TestAChmodAloneTriggersNothing(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(file, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	rule := &pb.Rule{Name: "chmod", Watch: []*pb.RuleMatcher{{Action: "include", Patterns: []string{"a.txt"}}}}
	w := NewWatcher(rule, filepath.Join(dir, ".devloop.yaml"), false)
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	next := func() (string, bool) {
		select {
		case p := <-w.EventChan():
			return p, true
		case <-time.After(700 * time.Millisecond):
			return "", false
		}
	}

	if err := os.Chmod(file, 0o600); err != nil {
		t.Fatal(err)
	}
	if p, got := next(); got {
		t.Fatalf("a chmod alone sent %s", p)
	}
	if err := os.WriteFile(file, []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, got := next(); !got {
		t.Fatal("a write sent nothing, so this test can't see events at all")
	}
}

// touch moves a file's modification time and raises only Chmod on macOS, and it still counts.
func TestATouchStillTriggers(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(file, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	rule := &pb.Rule{Name: "touch", Watch: []*pb.RuleMatcher{{Action: "include", Patterns: []string{"a.txt"}}}}
	w := NewWatcher(rule, filepath.Join(dir, ".devloop.yaml"), false)
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()
	later := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(file, later, later); err != nil {
		t.Fatal(err)
	}
	select {
	case <-w.EventChan():
	case <-time.After(700 * time.Millisecond):
		t.Fatal("a touch sent nothing")
	}
}

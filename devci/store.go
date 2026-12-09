package serve

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// keepDone is how many finished jobs state.json keeps. Older ones drop off; their logs stay.
const keepDone = 500

func (q *Queue) statePath() string { return filepath.Join(q.opts.Root, "state.json") }

func (q *Queue) load() error {
	b, err := os.ReadFile(q.statePath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &q.jobs); err != nil {
		return err
	}
	for _, j := range q.jobs {
		q.nextID = max(q.nextID, j.ID)
	}
	return nil
}

// saveLocked writes state.json. The caller holds q.mu. It writes a temporary file and renames
// it, so a crash mid-write leaves the old state.
func (q *Queue) saveLocked() {
	done := 0
	kept := q.jobs[:0:0]
	for i := len(q.jobs) - 1; i >= 0; i-- {
		j := q.jobs[i]
		if j.Done() {
			if done++; done > keepDone {
				continue
			}
		}
		kept = append(kept, j)
	}
	for l, r := 0, len(kept)-1; l < r; l, r = l+1, r-1 {
		kept[l], kept[r] = kept[r], kept[l]
	}
	q.jobs = kept
	b, err := json.MarshalIndent(q.jobs, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(q.opts.Root, 0o755); err != nil {
		return
	}
	tmp := q.statePath() + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, q.statePath())
	}
}

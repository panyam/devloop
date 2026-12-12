package devci

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	_ "modernc.org/sqlite" // the "sqlite" driver, pure Go
)

// History keeps finished runs and their steps in SQLite, for months and for queries across
// runs (#96). state.json stays the snapshot of what's live: the unfinished runs and the newest
// finished ones. History is rebuilt from it when the database is missing or corrupt.
type History struct {
	db *sql.DB
}

const historySchema = `
CREATE TABLE IF NOT EXISTS runs (
	id INTEGER PRIMARY KEY, repo TEXT NOT NULL, branch TEXT, kind TEXT, state TEXT,
	enqueued INTEGER, started INTEGER, finished INTEGER, job TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS runs_repo ON runs (repo, id);
CREATE INDEX IF NOT EXISTS runs_finished ON runs (finished);
CREATE TABLE IF NOT EXISTS steps (
	run_id INTEGER NOT NULL, name TEXT NOT NULL, passed INTEGER NOT NULL,
	duration_ms INTEGER, started INTEGER, ended INTEGER, details TEXT,
	PRIMARY KEY (run_id, name));
`

// medianOf is how many of a step's recent passing runs its median covers.
const medianOf = 30

// openHistory opens the database at path. When the file is missing, it creates it and records
// seed's finished runs, reading their steps from their logs. When the file fails SQLite's
// integrity check, it moves the file aside as <path>.corrupt-<time> and does the same.
func openHistory(path string, seed []Job) (*History, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	_, statErr := os.Stat(path)
	fresh := os.IsNotExist(statErr)
	h, err := openDB(path)
	if err == nil && !fresh {
		err = h.check()
	}
	if err != nil {
		if h != nil {
			h.Close()
		}
		if fresh {
			return nil, err
		}
		aside := fmt.Sprintf("%s.corrupt-%s", path, time.Now().Format("20060102-150405"))
		if err := os.Rename(path, aside); err != nil {
			return nil, err
		}
		os.Remove(path + "-wal")
		os.Remove(path + "-shm")
		fresh = true
		if h, err = openDB(path); err != nil {
			return nil, err
		}
	}
	if fresh {
		for _, j := range seed {
			if j.Done() {
				if err := h.Record(j, Steps(j)); err != nil {
					h.Close()
					return nil, err
				}
			}
		}
	}
	return h, nil
}

func openDB(path string) (*History, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(wal)")
	if err != nil {
		return nil, err
	}
	h := &History{db: db}
	if _, err := db.Exec(historySchema); err != nil {
		return h, err
	}
	return h, nil
}

func (h *History) check() error {
	var res string
	if err := h.db.QueryRow(`PRAGMA integrity_check`).Scan(&res); err != nil {
		return err
	}
	if res != "ok" {
		return fmt.Errorf("integrity check: %s", res)
	}
	return nil
}

// Close closes the database.
func (h *History) Close() error { return h.db.Close() }

func unixMS(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UnixMilli()
}

// stepMS is a step's duration: ci.sh's own when its details start with one, else the time
// between its start and result lines. ok is false when it has neither.
func stepMS(s Step) (int64, bool) {
	if d, err := time.ParseDuration(s.Duration); err == nil && s.Duration != "" {
		return d.Milliseconds(), true
	}
	if !s.Started.IsZero() && !s.Ended.IsZero() {
		return s.Ended.Sub(s.Started).Milliseconds(), true
	}
	return 0, false
}

// Record writes a finished run and its steps, replacing any earlier record of the same run.
func (h *History) Record(j Job, steps []Step) error {
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	tx, err := h.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT OR REPLACE INTO runs (id, repo, branch, kind, state, enqueued, started, finished, job)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		j.ID, j.Repo, j.Branch, j.Kind, j.State, unixMS(j.Enqueued), unixMS(j.Started), unixMS(j.Finished), string(b)); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM steps WHERE run_id = ?`, j.ID); err != nil {
		return err
	}
	for _, s := range steps {
		var ms any
		if d, ok := stepMS(s); ok {
			ms = d
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO steps (run_id, name, passed, duration_ms, started, ended, details)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, j.ID, s.Name, s.Passed, ms, unixMS(s.Started), unixMS(s.Ended), s.Details); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Prune deletes runs that finished before cutoff, with their steps.
func (h *History) Prune(cutoff time.Time) error {
	_, err := h.db.Exec(`DELETE FROM steps WHERE run_id IN (SELECT id FROM runs WHERE finished < ?);
		DELETE FROM runs WHERE finished < ?`, cutoff.UnixMilli(), cutoff.UnixMilli())
	return err
}

// MaxID returns the highest run ID recorded, or 0.
func (h *History) MaxID() (int, error) {
	var id sql.NullInt64
	err := h.db.QueryRow(`SELECT max(id) FROM runs`).Scan(&id)
	return int(id.Int64), err
}

// Median returns the median duration of step in repo's last medianOf runs before run before
// where the step passed, any branch. A failed step stops early, so it would pull the median
// down. of is how many runs it covers, 0 when none.
func (h *History) Median(repo, step string, before int) (ms int64, of int, err error) {
	rows, err := h.db.Query(`SELECT s.duration_ms FROM steps s JOIN runs r ON r.id = s.run_id
		WHERE r.repo = ? AND s.name = ? AND s.passed AND s.duration_ms IS NOT NULL AND r.id < ?
		ORDER BY r.id DESC LIMIT ?`, repo, step, before, medianOf)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	var ds []int64
	for rows.Next() {
		var d int64
		if err := rows.Scan(&d); err != nil {
			return 0, 0, err
		}
		ds = append(ds, d)
	}
	if len(ds) == 0 {
		return 0, 0, rows.Err()
	}
	slices.Sort(ds)
	n := len(ds)
	if n%2 == 1 {
		return ds[n/2], n, rows.Err()
	}
	return (ds[n/2-1] + ds[n/2]) / 2, n, rows.Err()
}

// stepsWithMedians is Steps with each step's median time from the history, over runs before j.
func (q *Queue) stepsWithMedians(j Job) []Step {
	steps := Steps(j)
	if q.history == nil {
		return steps
	}
	for i := range steps {
		steps[i].MedianMS, steps[i].MedianOf, _ = q.history.Median(j.Repo, steps[i].Name, j.ID)
	}
	return steps
}

// fmtMS writes ms as 42s or 2m30s, to the nearest second, as timeline.js's fmtDur does.
func fmtMS(ms int64) string {
	s := (ms + 500) / 1000
	if s < 60 {
		return fmt.Sprintf("%ds", s)
	}
	return fmt.Sprintf("%dm%ds", s/60, s%60)
}

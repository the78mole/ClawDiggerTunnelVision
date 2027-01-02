package store

import (
	"context"
	"time"
)

// Shown is a job that has an entry among the checks of its commit, or should get one.
type Shown struct {
	Job       int64
	Number    int
	Head      string
	Deep      bool
	Requested bool
	State     string // that of the job, or "batch" while an answer comes in one
	Reason    string
	Attempts  int
	Ready     time.Time
	Progress  string // as JSON
	Post      string // state of its result on the platform, empty: it does not go there
	Verdict   string
	Pending   int
	Run       int64  // of the entry, 0: there is none
	Shown     string // what the entry says now
}

// ToShow gives the jobs that have an entry among the checks or should get one, the oldest first. Those that ended without one
// stay without it, or an update of the service would add many old ones.
//
// @relation(REV-044, scope=function)
func (s *Store) ToShow(ctx context.Context, repository int64) (found []Shown, err error) {
	rows, err := s.db.QueryContext(ctx, "SELECT jobs.id, number, head, deep, requested, IIF(jobs.state = 'waiting' AND batched > 0 AND substr(jobs.reason, 1, ?2) <> ?3, "+
		"'batch', jobs.state), jobs.reason, jobs.attempts, jobs.ready, progress, COALESCE(posts.state, ''), COALESCE(verdict, ''), COALESCE(pending, 0), "+
		"COALESCE(run, 0), COALESCE(shown, '') FROM jobs LEFT JOIN posts ON posts.job = jobs.id LEFT JOIN checks ON checks.job = jobs.id "+
		"WHERE repository = ?1 AND number > 0 AND (run > 0 OR run IS NULL AND (jobs.state IN ('waiting', 'running') "+
		"OR jobs.state = 'done' AND posts.state = 'waiting' AND verdict = '')) ORDER BY jobs.id", repository, len(LimitMark), LimitMark)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var one Shown
		var ready int64
		if err := rows.Scan(&one.Job, &one.Number, &one.Head, &one.Deep, &one.Requested, &one.State, &one.Reason, &one.Attempts, &ready, &one.Progress,
			&one.Post, &one.Verdict, &one.Pending, &one.Run, &one.Shown); err != nil {
			return nil, err
		}
		one.Ready = time.UnixMilli(ready)
		found = append(found, one)
	}
	return found, rows.Err()
}

// KeepShown remembers the entry of a job. Without a run, it never gets one.
func (s *Store) KeepShown(ctx context.Context, job, run int64, shown string) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO checks (job, run, shown) VALUES (?, ?, ?) ON CONFLICT DO UPDATE SET run = excluded.run, shown = excluded.shown",
		job, run, shown)
	return err
}

// GiveUpChecks of a repository whose platform refuses them, after it was deactivated. Otherwise it would never be finished.
func (s *Store) GiveUpChecks(ctx context.Context, repository int64) error {
	_, err := s.db.ExecContext(ctx, "UPDATE checks SET run = 0 WHERE job IN (SELECT id FROM jobs WHERE repository = ?)", repository)
	return err
}

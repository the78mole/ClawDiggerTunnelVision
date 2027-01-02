package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Listed is a job for people.
type Listed struct {
	ID         int64
	Repository string
	Number     int // 0: the whole repository
	Head       string
	State      string
	Reason     string
	Ready      time.Time
	Cost       Money
	Lines      int
	Post       string // state of its result on the platform, empty: it does not go there
	PostReason string
}

// Newest jobs, the last one first.
func (s *Store) Newest(ctx context.Context, count int) (found []Listed, err error) {
	rows, err := s.db.QueryContext(ctx, "SELECT jobs.id, name, jobs.number, head, jobs.state, jobs.reason, jobs.ready, "+
		"(SELECT COALESCE(SUM(cost), 0) FROM spending WHERE job = jobs.id), COALESCE(lines, 0), COALESCE(posts.state, ''), COALESCE(posts.reason, '') "+
		"FROM jobs JOIN repositories ON repositories.id = repository LEFT JOIN reviews ON reviews.job = jobs.id LEFT JOIN posts ON posts.job = jobs.id "+
		"ORDER BY queued DESC LIMIT ?", count)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var one Listed
		var ready int64
		if err := rows.Scan(&one.ID, &one.Repository, &one.Number, &one.Head, &one.State, &one.Reason, &ready, &one.Cost, &one.Lines, &one.Post, &one.PostReason); err != nil {
			return nil, err
		}
		one.Ready = time.UnixMilli(ready)
		found = append(found, one)
	}
	return found, rows.Err()
}

// Text of a review for people, or ErrUnknown.
func (s *Store) Text(ctx context.Context, job int64) (title, text string, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT name || IIF(jobs.number > 0, '#' || jobs.number, '') || ' ' || title, text FROM reviews JOIN jobs ON jobs.id = job "+
		"JOIN repositories ON repositories.id = repository WHERE job = ?", job).Scan(&title, &text)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrUnknown
	}
	return title, text, err
}

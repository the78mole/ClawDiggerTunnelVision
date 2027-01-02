package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Post is a result that waits to be written to the platform.
type Post struct {
	Job          int64
	RepositoryID int64
	Repository   string // the name that it has now
	Platform     int64  // its number there
	Number       int
	Head         string
	Target       string
	Data         []byte
	Settings     []byte
	Guide        string // as JSON, empty: nobody has asked the model, "null": it gave no answer
	Attempts     int
	Newer        bool    // a newer review of the pull request replaces it
	Standing     []int64 // the jobs up to the last review that stands in the pull request
}

// NextPost that is ready, or nil. It stays the next one until it is finished or postponed, also after a restart.
func (s *Store) NextPost(ctx context.Context, platform string, now time.Time) (*Post, error) {
	found := &Post{}
	err := s.db.QueryRowContext(ctx, `SELECT jobs.id, jobs.repository, name, repositories.number, jobs.number, head, target, data, settings, guide,
    posts.attempts, `+newerPost+`
FROM posts JOIN jobs ON jobs.id = posts.job JOIN reviews ON reviews.job = jobs.id JOIN repositories ON repositories.id = jobs.repository
WHERE posts.state = 'waiting' AND new_guide = 0 AND posts.ready <= ? AND platform = ? AND key IS NOT NULL ORDER BY jobs.id LIMIT 1`, millis(now), platform).
		Scan(&found.Job, &found.RepositoryID, &found.Repository, &found.Platform, &found.Number, &found.Head, &found.Target, &found.Data, &found.Settings,
			&found.Guide, &found.Attempts, &found.Newer)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // described above
	}
	if err != nil {
		return nil, err
	}
	// The order in the queue counts, because a job whose commit comes back waits again with its old number.
	found.Standing, err = s.numbers(ctx, "SELECT id FROM jobs WHERE repository = ?1 AND number = ?2 AND queued <= (SELECT MAX(queued) FROM jobs JOIN posts ON job = id "+
		"WHERE repository = ?1 AND number = ?2 AND queued < (SELECT queued FROM jobs WHERE id = ?3) AND (posts.state = 'done' OR verdict <> ''))",
		found.RepositoryID, found.Number, found.Job)
	return found, err
}

// newerPost says whether a newer review of the same pull request was written, or waits for that.
const newerPost = `EXISTS (SELECT 1 FROM posts AS other JOIN jobs AS of ON of.id = other.job
        WHERE of.repository = jobs.repository AND of.number = jobs.number AND of.queued > jobs.queued)`

// WhereFrom gives the repository of a review, and whether a newer one of the same pull request stands there already.
func (s *Store) WhereFrom(ctx context.Context, job int64) (repository string, hasNewer bool, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT name, "+newerPost+" FROM jobs JOIN repositories ON repositories.id = jobs.repository JOIN reviews ON job = jobs.id WHERE jobs.id = ?", job).
		Scan(&repository, &hasNewer)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrUnknown
	}
	return repository, hasNewer, err
}

// PostponePost after a failure.
func (s *Store) PostponePost(ctx context.Context, job int64, ready time.Time, reason string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE posts SET ready = ?, reason = ?, attempts = attempts + 1 WHERE job = ?", millis(ready), reason, job)
	return err
}

// EndPost that is not written, and keeps what stands on the platform from before.
func (s *Store) EndPost(ctx context.Context, job int64, state, reason string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE posts SET state = ?, reason = ? WHERE job = ?", state, reason, job)
	return err
}

// EarlierGuide is that of the last review before this one that has read the code. It is empty if the model gave none, because
// an older one would not fit what has changed since.
func (s *Store) EarlierGuide(ctx context.Context, post *Post) (guide string, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT IIF(guide = 'null', '', COALESCE(guide, '')) FROM reviews JOIN jobs ON jobs.id = reviews.job LEFT JOIN posts ON posts.job = jobs.id "+
		"WHERE repository = ? AND number = ? AND queued < (SELECT queued FROM jobs WHERE id = ?) AND ("+hasRead+" OR guide NOT IN ('', 'null')) ORDER BY queued DESC LIMIT 1", post.RepositoryID, post.Number, post.Job).Scan(&guide)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return guide, err
}

// hasRead: the model has read the code for this review. Otherwise only packages were compared.
const hasRead = "COALESCE(json_extract(data, '$.usage.calls'), 0) > 0"

// GuideOrder is a finished review for which the model still has to write the guide.
type GuideOrder struct {
	Job
	Base     string
	Attempts int
}

// ClaimGuide gives the next order of this kind, or nil. It is given again if its worker disappears.
func (s *Store) ClaimGuide(ctx context.Context, now time.Time, lease time.Duration) (*GuideOrder, error) {
	var found *GuideOrder
	err := s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var job, number int64
		err := tx.QueryRowContext(ctx, "UPDATE posts SET guide_lease = guide_lease + 1, guide_until = ? WHERE job = (SELECT job FROM posts "+
			"WHERE new_guide = 1 AND state = 'waiting' AND ready <= ? AND guide_until <= ? ORDER BY job LIMIT 1) RETURNING job, guide_lease",
			millis(now.Add(lease)), millis(now), millis(now)).Scan(&job, &number)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		one := &GuideOrder{}
		one.Lease = Lease{Job: job, number: -number}
		if err := tx.QueryRowContext(ctx, "SELECT repository, number, head, target, title, body, base, posts.attempts FROM jobs JOIN posts ON posts.job = jobs.id WHERE jobs.id = ?", job).
			Scan(&one.Repository, &one.Number, &one.Head, &one.Target, &one.Title, &one.Body, &one.Base, &one.Attempts); err != nil {
			return err
		}
		found = one
		return nil
	})
	return found, err
}

// FinishGuide keeps what the model has written, as JSON, and lets the result be written. An empty one changes nothing.
func (s *Store) FinishGuide(ctx context.Context, lease Lease, guide string) error {
	result, err := s.db.ExecContext(ctx, "UPDATE posts SET new_guide = 0, guide_until = 0, attempts = 0, guide = IIF(?1 <> '', ?1, guide) "+
		"WHERE job = ?2 AND guide_lease = -?3 AND new_guide = 1", guide, lease.Job, lease.number)
	return changed(result, err, ErrLeaseLost)
}

// RetryGuide later. failed counts as an attempt.
func (s *Store) RetryGuide(ctx context.Context, lease Lease, ready time.Time, failed bool) error {
	result, err := s.db.ExecContext(ctx, "UPDATE posts SET guide_until = 0, attempts = attempts + ?, ready = ? WHERE job = ? AND guide_lease = -? AND new_guide = 1",
		failed, millis(ready), lease.Job, lease.number)
	return changed(result, err, ErrLeaseLost)
}

// EarlierFix is what an earlier review has found fixed, as the engine has written it.
type EarlierFix struct {
	Head string // the commit
	Data []byte
}

// EarlierFixes of the same pull request before this job, the newest first.
func (s *Store) EarlierFixes(ctx context.Context, post *Post) (found []EarlierFix, err error) {
	rows, err := s.db.QueryContext(ctx, "SELECT jobs.head, value FROM reviews JOIN jobs ON jobs.id = job, json_each(data, '$.fixed') "+
		"WHERE repository = ? AND number = ? AND queued < (SELECT queued FROM jobs WHERE id = ?) AND json_each.type = 'object' ORDER BY queued DESC, key", post.RepositoryID, post.Number, post.Job)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var one EarlierFix
		if err := rows.Scan(&one.Head, &one.Data); err != nil {
			return nil, err
		}
		found = append(found, one)
	}
	return found, rows.Err()
}

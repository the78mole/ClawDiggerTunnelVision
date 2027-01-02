package store

// @relation(REV-022, REV-054, REV-088, scope=file)

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/approval"
)

// Review is the result of a job.
type Review struct {
	Base     string   // from which commit on it has seen the change
	Unread   []string // files of the change that it does not read
	Findings int
	Model    string
	Lines    int
	Data     []byte
	Text     string // for people
	Settings []byte // what its texts on the platform need of the settings, as JSON
	Guide    string // of the model, as JSON, empty: it was not asked
}

// Earlier review of the same pull request.
type Earlier struct {
	Job    int64
	Unread []string
	Data   []byte
}

// Before gives the last review of the same pull request before this job, or nil.
func (s *Store) Before(ctx context.Context, job *Job) (*Earlier, error) {
	found, unread := &Earlier{}, sql.NullString{}
	err := s.db.QueryRowContext(ctx, "SELECT job, unread, data FROM reviews JOIN jobs ON jobs.id = job WHERE repository = ? AND number = ? "+
		"AND queued < (SELECT queued FROM jobs WHERE id = ?) ORDER BY queued DESC LIMIT 1", job.Repository, job.Number, job.Job).Scan(&found.Job, &unread, &found.Data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // described above
	}
	if err == nil && unread.Valid {
		err = json.Unmarshal([]byte(unread.String), &found.Unread)
	}
	return found, err
}

// Size and cost of a finished review.
type Size struct {
	Lines int
	Cost  Money
}

// Sizes of the last reviews with a model, without the cheaper batches.
func (s *Store) Sizes(ctx context.Context, model string) (found []Size, err error) {
	rows, err := s.db.QueryContext(ctx, "SELECT lines, (SELECT COALESCE(SUM(cost), 0) FROM spending WHERE spending.job = reviews.job) "+
		"FROM reviews JOIN jobs ON jobs.id = job WHERE reviews.model = ? AND batched = 0 AND number > 0 ORDER BY at DESC, job DESC LIMIT 20", model)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var one Size
		if err := rows.Scan(&one.Lines, &one.Cost); err != nil {
			return nil, err
		}
		found = append(found, one)
	}
	return found, rows.Err()
}

// AddNoteOnce adds a note of this kind, except if the pull request was told that already since its last review. always: it
// gets the note in any case, and the next one is no news.
func (s *Store) AddNoteOnce(ctx context.Context, repository int64, number int, kind, text string, always bool, now time.Time) error {
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, "INSERT INTO told (repository, number, text) VALUES (?, ?, ?) ON CONFLICT DO NOTHING", repository, number, kind)
		if err := changed(result, err, ErrUnknown); errors.Is(err, ErrUnknown) && !always {
			return nil
		} else if err != nil && !errors.Is(err, ErrUnknown) {
			return err
		}
		return addNote(ctx, tx, repository, number, text, now)
	})
}

// KeepReview ends the job with its result, which then waits to be written to the platform if publish is set.
func (s *Store) KeepReview(ctx context.Context, lease Lease, review Review, publish bool, now time.Time) error {
	unread, err := list(review.Unread)
	if err != nil {
		return err
	}
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, "UPDATE jobs SET state = 'done', reason = '', estimate = 0, base = ?, unread = ? "+
			"WHERE id = ? AND lease = ? AND state = 'running'", review.Base, unread, lease.Job, lease.number)
		if err := changed(result, err, ErrLeaseLost); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO reviews (job, findings, model, lines, at, data, text, settings) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
			lease.Job, review.Findings, review.Model, review.Lines, millis(now), review.Data, review.Text, string(review.Settings)); err != nil {
			return err
		}
		// They were only for going on after an interruption, and are large.
		if _, err := tx.ExecContext(ctx, "DELETE FROM answers WHERE job = ?", lease.Job); err != nil {
			return err
		}
		// The limits had room, so the next wait for them is news.
		if _, err := tx.ExecContext(ctx, "DELETE FROM told WHERE (repository, number) = (SELECT repository, number FROM jobs WHERE id = ?)",
			lease.Job); err != nil || !publish {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO posts (job, ready, guide) VALUES (?, ?, ?)", lease.Job, millis(now), review.Guide)
		return err
	})
}

// KeepSame ends a job without a review of its own: nothing that is reviewed is new since the last one, so that one also
// holds for this commit.
func (s *Store) KeepSame(ctx context.Context, lease Lease, base string, unread []string, reason string) error {
	files, err := list(unread)
	if err != nil {
		return err
	}
	return s.held(ctx, lease, "state = 'skipped', reason = ?, estimate = 0, base = ?, unread = ?", reason, base, files)
}

func list(paths []string) (string, error) {
	if paths == nil {
		paths = []string{}
	}
	text, err := json.Marshal(paths)
	return string(text), err
}

// Posted is how a review stands on the platform.
type Posted struct {
	State         string // "done", "skipped", "superseded" or "failed"
	Reason        string
	Verdict       string
	Pending       int
	Conversations map[int64]bool // whether those with a finding are closed, by their first comment
}

// FinishPost records that a review was written.
func (s *Store) FinishPost(ctx context.Context, job int64, posted Posted) error {
	if posted.Conversations == nil {
		posted.Conversations = map[int64]bool{}
	}
	talks, err := json.Marshal(posted.Conversations)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, "UPDATE posts SET state = ?, reason = ?, verdict = ?, pending = ?, conversations = ?, new_guide = 0 "+
		"WHERE job = ?", posted.State, posted.Reason, posted.Verdict, posted.Pending, string(talks), job)
	return changed(result, err, ErrUnknown)
}

// LastReview of a pull request, 0: there is none.
func (s *Store) LastReview(ctx context.Context, repository int64, number int) (job int64, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT job FROM reviews JOIN jobs ON jobs.id = job WHERE repository = ? AND number = ? ORDER BY queued DESC LIMIT 1",
		repository, number).Scan(&job)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return job, err
}

// WriteAgain lets a review wait to be written. newGuide: the model writes the guide again. comment is the one with the
// command, 0: no person has asked for it, and then no model is asked either. It is also asked if a person has ordered this and
// the review has read the code, but there is no guide: it was not written before, or the model gave no answer.
func (s *Store) WriteAgain(ctx context.Context, job, comment int64, newGuide bool, now time.Time) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO posts (job, ready, comment, new_guide) SELECT job, ?2, ?3, ?4 OR ?3 <> 0 AND "+hasRead+" FROM reviews WHERE job = ?1 ON CONFLICT (job) DO UPDATE "+
		"SET state = 'waiting', reason = '', attempts = 0, ready = ?2, comment = ?3, new_guide = MAX(new_guide, ?4, excluded.new_guide AND guide IN ('', 'null'))",
		job, millis(now), comment, newGuide)
	return err
}

// List of findings as it stands in a pull request.
type List struct {
	Job           int64
	Conversations map[int64]bool // whether those with a finding were closed then, nil: not known
}

// LastList of a pull request, or nil: it has none, or it is written just now, which waiting tells.
func (s *Store) LastList(ctx context.Context, repository int64, number int) (found *List, waiting bool, err error) {
	var state string
	var findings int
	var talks sql.NullString
	found = &List{}
	err = s.db.QueryRowContext(ctx, "SELECT job, posts.state, conversations, findings FROM posts JOIN jobs ON jobs.id = posts.job "+
		"JOIN reviews USING (job) WHERE repository = ? AND number = ? ORDER BY queued DESC LIMIT 1", repository, number).
		Scan(&found.Job, &state, &talks, &findings)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, err
	}
	if state != "done" || findings == 0 {
		return nil, state == "waiting", nil
	}
	if talks.Valid {
		err = json.Unmarshal([]byte(talks.String), &found.Conversations)
	}
	return found, false, err
}

// Written is what an approval of the commit head has to know of the newest review of the pull request, or nil.
func (s *Store) Written(ctx context.Context, repository int64, number int, head string) (*approval.Review, error) {
	found := &approval.Review{}
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM jobs WHERE repository = ? AND number = ? "+
		"AND state IN ('waiting', 'running'))", repository, number).Scan(&found.Busy); err != nil {
		return nil, err
	}
	var job int64
	var of, base string
	var unread sql.NullString
	err := s.db.QueryRowContext(ctx, "SELECT jobs.id, head, base, unread, posts.state, verdict, pending FROM posts JOIN jobs ON jobs.id = posts.job "+
		"WHERE repository = ? AND number = ? ORDER BY queued DESC LIMIT 1", repository, number).
		Scan(&job, &of, &base, &unread, &found.State, &found.Verdict, &found.Pending)
	if errors.Is(err, sql.ErrNoRows) {
		if found.Busy { // the first one is to come
			return found, nil
		}
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if of != head || !unread.Valid || base == "" {
		// A later commit without anything new for the review.
		err := s.db.QueryRowContext(ctx, "SELECT base, unread FROM jobs WHERE repository = ? AND number = ? AND head = ? AND queued > (SELECT queued FROM jobs WHERE id = ?) "+
			"AND state = 'skipped' AND base <> '' AND unread IS NOT NULL ORDER BY queued DESC LIMIT 1", repository, number, head, job).Scan(&base, &unread)
		if errors.Is(err, sql.ErrNoRows) {
			return found, nil
		} else if err != nil {
			return nil, err
		}
	}
	found.Base = base
	return found, json.Unmarshal([]byte(unread.String), &found.Unread)
}

package store

// @relation(REV-052, REV-120, scope=file)

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// States of a part of a whole repository. One that is left never gets a review here, but another job can go on with it.
const (
	PartOpen  = "open"
	PartBegun = "begun"
	PartDone  = "done"
	PartLeft  = "left"
)

// Reasons why a person has ended the review of a whole repository.
const (
	Stopped = "somebody has stopped it"
	Aborted = "somebody has stopped it at once"
)

// ErrBusy means that a repository has a review as a whole already, which waits or runs.
var ErrBusy = errors.New("a review of the whole repository waits or runs already")

// firstPart separates the answers for the parts from those for the texts of a job.
const firstPart = 10

// AnswersOf says under which number the answers for a part of a whole repository are kept.
func AnswersOf(part int) int { return firstPart + part }

// Whole is the review of a whole repository.
type Whole struct {
	Batch       bool
	FinishBy    time.Time // zero: whenever the batches are
	Ended       string    // why no other part begins
	LeftOut     []string
	Done, Total int // parts, together with those of the jobs that this one goes on with
}

// Part of a whole repository.
type Part struct {
	Number   int
	Lines    int
	Files    []string
	State    string
	Estimate Money
	Ready    time.Time
	Attempts int // that have failed
}

// chain has the job ?1 and all those that it goes on with.
const chain = "WITH RECURSIVE chain (job) AS (SELECT ?1 UNION SELECT continues FROM wholes JOIN chain USING (job) WHERE continues IS NOT NULL) "

// openWhole gives the review of a whole repository that waits or runs, or that nobody has confirmed yet. 0: there is none.
func openWhole(ctx context.Context, db querier, repository int64) (job int64, state string, counted bool, err error) {
	err = db.QueryRowContext(ctx, "SELECT id, state, EXISTS (SELECT 1 FROM wholes WHERE job = jobs.id) FROM jobs WHERE repository = ? AND number = 0 "+
		"AND state IN ('offered', 'waiting', 'running') ORDER BY queued DESC LIMIT 1", repository).Scan(&job, &state, &counted)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return job, state, counted, err
}

// makeRoom for a new estimate. It replaces one that nobody has confirmed.
func makeRoom(ctx context.Context, tx *sql.Tx, repository int64) error {
	job, state, counted, err := openWhole(ctx, tx, repository)
	if job == 0 || err != nil {
		return err
	}
	if state == "running" || state == "waiting" && counted {
		return ErrBusy
	}
	_, err = tx.ExecContext(ctx, "UPDATE jobs SET state = 'skipped', reason = 'replaced by a newer estimate' WHERE id = ?", job)
	return err
}

// Estimate orders that the files of a whole repository are counted. Nothing begins before somebody confirms the price.
func (s *Store) Estimate(ctx context.Context, order Order, now time.Time) (job int64, err error) {
	if order.Head == "" || order.Number != 0 {
		return 0, errors.New("this is no whole repository")
	}
	order.Requested, order.Ready, order.Target = true, now, order.Head
	err = s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if err := makeRoom(ctx, tx, order.Repository); err != nil {
			return err
		}
		return insert(ctx, tx, order, "waiting", "", now).Scan(&job)
	})
	return job, err
}

// Offer ends the count of the files. Lines, Files and Estimate of the parts matter here. The review keeps the model for which
// the estimate is.
func (s *Store) Offer(ctx context.Context, lease Lease, model string, parts []Part, leftOut []string) error {
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if err := held(ctx, tx, lease, "state = 'offered', reason = '', attempts = 0, crashes = 0, model = ?", model); err != nil {
			return err
		}
		files, err := list(leftOut)
		if err != nil {
			return err
		}
		return addParts(ctx, tx, lease.Job, parts, files, sql.NullInt64{})
	})
}

func addParts(ctx context.Context, tx *sql.Tx, job int64, parts []Part, leftOut string, continues sql.NullInt64) error {
	if _, err := tx.ExecContext(ctx, "INSERT INTO wholes (job, left_out, mark, continues) VALUES (?, ?, ?, ?)", job, leftOut, rand.Text(), continues); err != nil {
		return err
	}
	for i, one := range parts {
		files, err := list(one.Files)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO parts (job, number, lines, files, estimate) VALUES (?, ?, ?, ?, ?)", job, i+1, one.Lines, files, one.Estimate); err != nil {
			return err
		}
	}
	return nil
}

// Offered review of a whole repository, or the one that somebody can stop.
type Offered struct {
	Repository int64
	State      string
	Estimate   Money // without batches, of what has not begun
}

// WholeJob gives the review of a whole repository that is not finished, or ErrUnknown.
func (s *Store) WholeJob(ctx context.Context, job int64) (found Offered, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT repository, state, (SELECT COALESCE(SUM(estimate), 0) FROM parts WHERE job = jobs.id AND parts.state = 'open') "+
		"FROM jobs WHERE id = ? AND number = 0 AND state IN ('offered', 'waiting', 'running')", job).Scan(&found.Repository, &found.State, &found.Estimate)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrUnknown
	}
	return found, err
}

// Start of an offered review.
type Start struct {
	At       time.Time
	Batch    bool
	FinishBy time.Time // zero: whenever the batches are
	Payer    string
	Way      string
	Budget   *Budget // of the payer, which has to be enough for all parts
}

// StartWhole confirms an offer, or is ErrUnknown if it does not wait for that any more. inBatch gives the price of a part with
// batches. An error of the type OverBudget changes nothing.
//
// @relation(REV-073, REV-100, scope=function)
func (s *Store) StartWhole(ctx context.Context, job int64, how Start, inBatch func(Money) Money, now time.Time) error {
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, "UPDATE jobs SET state = 'waiting', ready = ?, payer = ?, way = ?, queued = "+nextInQueue+" WHERE id = ? AND state = 'offered'",
			millis(how.At), how.Payer, how.Way, job)
		if err := changed(result, err, ErrUnknown); err != nil {
			return err
		}
		finish := int64(0)
		if !how.FinishBy.IsZero() {
			finish = millis(how.FinishBy)
		}
		if _, err := tx.ExecContext(ctx, "UPDATE wholes SET batch = ?, finish_by = ? WHERE job = ?", how.Batch, finish, job); err != nil {
			return err
		}
		parts, err := partsOf(ctx, tx, job)
		if err != nil {
			return err
		}
		var needed Money
		for _, one := range parts {
			if how.Batch {
				one.Estimate = inBatch(one.Estimate)
				if _, err := tx.ExecContext(ctx, "UPDATE parts SET estimate = ? WHERE job = ? AND number = ?", one.Estimate, job, one.Number); err != nil {
					return err
				}
			}
			needed += one.Estimate
		}
		if how.Budget == nil || needed == 0 { // only putting the finished parts together is free
			return nil
		}
		if has, err := left(ctx, tx, *how.Budget, now, job); err != nil {
			return err
		} else if needed > has {
			return &OverBudget{needed, max(0, has)}
		}
		return nil
	})
}

// ContinueWhole offers the parts that the last review has left, of the same commit, so that all findings belong to one state.
// price says what a part costs with a model. If all parts are finished, but there is no result, only that is left. ErrUnknown:
// nothing is left.
//
// @relation(REV-103, scope=function)
func (s *Store) ContinueWhole(ctx context.Context, repository int64, price func(model string, lines int) (Money, error), now time.Time) (job int64, err error) {
	err = s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if err := makeRoom(ctx, tx, repository); err != nil {
			return err
		}
		order := Order{Repository: repository, Requested: true, Ready: now}
		var before int64
		var model, leftOut string
		var hasResult bool
		err := tx.QueryRowContext(ctx, "SELECT id, head, title, deep, model, left_out, EXISTS (SELECT 1 FROM reviews WHERE job = id "+
			"OR job IN (SELECT next.job FROM wholes AS next WHERE next.continues = id)) FROM jobs JOIN wholes ON job = id WHERE repository = ? AND number = 0 "+
			"AND EXISTS (SELECT 1 FROM parts WHERE job = id AND parts.state = 'done') ORDER BY queued DESC LIMIT 1", repository).
			Scan(&before, &order.Head, &order.Title, &order.Deep, &model, &leftOut, &hasResult)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrUnknown
		} else if err != nil {
			return err
		}
		all, err := partsOf(ctx, tx, before)
		if err != nil {
			return err
		}
		var rest []Part
		for _, one := range all {
			if one.State == PartDone {
				continue
			}
			if one.Estimate, err = price(model, one.Lines); err != nil {
				return err
			}
			rest = append(rest, one)
		}
		if len(rest) == 0 && hasResult {
			return ErrUnknown
		}
		order.Target = order.Head
		if err := insert(ctx, tx, order, "offered", "", now).Scan(&job); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE jobs SET model = ? WHERE id = ?", model, job); err != nil {
			return err
		}
		return addParts(ctx, tx, job, rest, leftOut, sql.NullInt64{Int64: before, Valid: true})
	})
	return job, err
}

// StopWhole ends the review of a whole repository, or is ErrUnknown if it has ended already. Parts that have begun are still
// finished, except with atOnce. What is finished becomes the result.
//
// @relation(REV-120, REV-076, scope=function)
func (s *Store) StopWhole(ctx context.Context, job int64, atOnce bool, now time.Time) error {
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		// Until somebody has confirmed the price, nothing has begun.
		result, err := tx.ExecContext(ctx, "UPDATE jobs SET lease = lease + (state = 'running'), state = 'skipped', reason = 'not started', estimate = 0 WHERE id = ? AND number = 0 "+
			"AND (state = 'offered' OR state IN ('waiting', 'running') AND NOT EXISTS (SELECT 1 FROM wholes WHERE job = id))", job)
		if err := changed(result, err, ErrUnknown); !errors.Is(err, ErrUnknown) {
			return err
		}
		reason := Stopped
		if atOnce {
			reason = Aborted
		}
		if err := leaveOpen(ctx, tx, "number = 0 AND state IN ('waiting', 'running') AND id = ?", job, reason); err != nil {
			return err
		}
		change := "ready = MIN(ready, ?)"
		if atOnce { // who works on it loses the job, and so the request that is under way is the last one
			change = "ready = ?, lease = lease + (state = 'running'), state = 'waiting', estimate = 0"
			if err := drop(ctx, tx, job, "state IN ('open', 'begun')", 0); err != nil {
				return err
			}
		}
		result, err = tx.ExecContext(ctx, "UPDATE jobs SET "+change+" WHERE id = ? AND number = 0 AND state IN ('waiting', 'running')", millis(now), job)
		return changed(result, err, ErrUnknown)
	})
}

// leaveOpen lets no other part begin in the jobs that fit a condition with one value.
func leaveOpen(ctx context.Context, tx *sql.Tx, jobs string, value int64, reason string) error {
	// "jobs" is one of the texts in this package, never something from outside.
	chosen := "job IN (SELECT id FROM jobs WHERE " + jobs + ")"
	if _, err := tx.ExecContext(ctx, "UPDATE wholes SET ended = ? WHERE ended = '' AND "+chosen, reason, value); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "UPDATE parts SET state = 'left' WHERE state = 'open' AND "+chosen, value)
	return err
}

// drop parts of a job that fit a condition with one value, together with their answers. Batches are taken back.
func drop(ctx context.Context, tx *sql.Tx, job int64, parts string, value int) error {
	// "parts" is one of the texts in this file, never something from outside. The value 0 is for a condition without one.
	chosen := "(SELECT number + ?2 FROM parts WHERE job = ?1 AND " + parts + " AND ?3 = ?3)"
	for _, statement := range []string{
		"UPDATE batches SET taken_back = 1 WHERE batch IN (SELECT json_extract(data, '$.batch') FROM answers WHERE job = ?1 AND part IN " + chosen + ")",
		"DELETE FROM answers WHERE job = ?1 AND part IN " + chosen,
		"UPDATE parts SET state = 'left' WHERE job = ?1 AND number + ?2 IN " + chosen,
	} {
		if _, err := tx.ExecContext(ctx, statement, job, firstPart, value); err != nil {
			return err
		}
	}
	return nil
}

// Whole gives the review of a whole repository, or ErrUnknown if its files still have to be counted.
func (s *Store) Whole(ctx context.Context, job int64) (*Whole, error) {
	found := &Whole{}
	var finish int64
	var leftOut string
	err := s.db.QueryRowContext(ctx, chain+"SELECT batch, finish_by, ended, left_out, (SELECT COUNT(*) FROM parts JOIN chain USING (job) WHERE state = 'done'), "+
		"(SELECT COUNT(*) FROM parts JOIN chain USING (job) WHERE state = 'done' OR job = ?1) FROM wholes WHERE job = ?1", job).
		Scan(&found.Batch, &finish, &found.Ended, &leftOut, &found.Done, &found.Total)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUnknown
	} else if err != nil {
		return nil, err
	}
	if finish > 0 {
		found.FinishBy = time.UnixMilli(finish)
	}
	return found, json.Unmarshal([]byte(leftOut), &found.LeftOut)
}

// Parts of a job, without those of the jobs that it goes on with.
func (s *Store) Parts(ctx context.Context, job int64) ([]Part, error) { return partsOf(ctx, s.db, job) }

func partsOf(ctx context.Context, db interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}, job int64) (found []Part, err error) {
	rows, err := db.QueryContext(ctx, "SELECT number, lines, files, state, estimate, ready, attempts FROM parts WHERE job = ? ORDER BY number", job)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var one Part
		var files string
		var ready int64
		if err := rows.Scan(&one.Number, &one.Lines, &files, &one.State, &one.Estimate, &ready, &one.Attempts); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(files), &one.Files); err != nil {
			return nil, err
		}
		one.Ready = time.UnixMilli(ready)
		found = append(found, one)
	}
	return found, rows.Err()
}

// BeginPart reserves the estimate of a part, if it fits into the limits next to everything that has begun. For one that has
// begun already, only what comes on top has to fit, such as the price without batches. ErrUnknown: it was left in the
// meantime.
//
// @relation(REV-120, scope=function)
func (s *Store) BeginPart(ctx context.Context, lease Lease, part int, estimate Money, limits Limits, now time.Time) (Verdict, error) {
	if estimate < 0 {
		return Verdict{}, errNegative
	}
	var verdict Verdict
	err := s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var order Order
		var state sql.NullString
		var reserved Money
		err := tx.QueryRowContext(ctx, "SELECT repository, payer, parts.state, COALESCE(parts.estimate, 0) FROM jobs LEFT JOIN parts ON parts.job = id AND parts.number = ? "+
			"WHERE id = ? AND lease = ? AND jobs.state = 'running'", part, lease.Job, lease.number).Scan(&order.Repository, &order.Payer, &state, &reserved)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrLeaseLost
		} else if err != nil {
			return err
		}
		needed := estimate
		switch state.String {
		case PartOpen:
		case PartBegun:
			needed = max(0, estimate-reserved)
		default:
			return ErrUnknown
		}
		windows, err := windowsFor(ctx, tx, limits, order, now)
		if err != nil {
			return err
		}
		// The other parts of this job count, too.
		verdict, err = checked(ctx, tx, windows, needed, lease.Job, othersRest, false, now)
		if err != nil || !verdict.Start {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE parts SET state = 'begun', estimate = MAX(?, estimate * (state = 'begun')) WHERE job = ? AND number = ?",
			estimate, lease.Job, part); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "UPDATE jobs SET estimate = MAX(estimate, (SELECT COALESCE(SUM(cost), 0) FROM spending WHERE job = jobs.id)) + ? WHERE id = ?",
			needed, lease.Job)
		return err
	})
	return verdict, err
}

// KeepPart is the result of a part. price: what it has cost, as if there were no batches.
func (s *Store) KeepPart(ctx context.Context, lease Lease, part int, data []byte, price Money) error {
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, "UPDATE parts SET state = 'done', data = ?, price = ? WHERE job = ? AND number = ? AND state = 'begun'", data, price, lease.Job, part)
		if err := changed(result, err, ErrLeaseLost); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM answers WHERE job = ? AND (part = ? OR part < ?)", lease.Job, AnswersOf(part), firstPart); err != nil {
			return err
		}
		return held(ctx, tx, lease, "attempts = 0, progress = '', estimate = "+stillReserved)
	})
}

// stillReserved is enough for the parts that have begun, and no more than before.
const stillReserved = "MIN(estimate, (SELECT COALESCE(SUM(cost), 0) FROM spending WHERE job = jobs.id) + " +
	"(SELECT COALESCE(SUM(parts.estimate), 0) FROM parts WHERE job = jobs.id AND parts.state = 'begun'))"

// LaterPart goes on with a part not before ready. failed counts as an attempt. Without an answer so far, it has not begun.
func (s *Store) LaterPart(ctx context.Context, lease Lease, part int, ready time.Time, failed bool) error {
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE parts SET ready = ?1, attempts = attempts + ?2, state = CASE WHEN EXISTS (SELECT 1 FROM answers WHERE job = ?3 AND part = ?4) "+
			"THEN state WHEN EXISTS (SELECT 1 FROM wholes WHERE job = ?3 AND ended <> '') THEN 'left' ELSE 'open' END WHERE job = ?3 AND number = ?5 AND state = 'begun'",
			millis(ready), failed, lease.Job, AnswersOf(part), part); err != nil {
			return err
		}
		return held(ctx, tx, lease, "estimate = "+stillReserved)
	})
}

// LeaveParts lets no other part begin. failed is one that has begun and is given up, 0: there is none.
//
// @relation(REV-127, scope=function)
func (s *Store) LeaveParts(ctx context.Context, lease Lease, reason string, failed int) error {
	return s.leave(ctx, lease, reason, "state = 'begun' AND number = ?3", failed)
}

// LeaveAllParts also gives up those that have begun.
func (s *Store) LeaveAllParts(ctx context.Context, lease Lease, reason string) error {
	return s.leave(ctx, lease, reason, "state = 'begun'", 0)
}

func (s *Store) leave(ctx context.Context, lease Lease, reason, parts string, value int) error {
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if err := leaveOpen(ctx, tx, "id = ?", lease.Job, reason); err != nil {
			return err
		}
		if err := drop(ctx, tx, lease.Job, parts, value); err != nil {
			return err
		}
		return held(ctx, tx, lease, "attempts = 0, estimate = "+stillReserved)
	})
}

// DoneParts are the results of all finished parts, also of the jobs that this one goes on with, which come first.
func (s *Store) DoneParts(ctx context.Context, job int64) (found []json.RawMessage, err error) {
	rows, err := s.db.QueryContext(ctx, chain+"SELECT data FROM parts JOIN chain USING (job) JOIN jobs ON jobs.id = job WHERE parts.state = 'done' ORDER BY queued, parts.number", job)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var one []byte
		if err := rows.Scan(&one); err != nil {
			return nil, err
		}
		found = append(found, one)
	}
	return found, rows.Err()
}

// PartSizes are the last finished parts with a model, and what they cost without batches.
func (s *Store) PartSizes(ctx context.Context, model string) (found []Size, err error) {
	rows, err := s.db.QueryContext(ctx, "SELECT lines, price FROM parts JOIN jobs ON jobs.id = job WHERE parts.state = 'done' AND price > 0 AND model = ? "+
		"ORDER BY job DESC, parts.number DESC LIMIT 40", model)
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

// OnPlatform is where the result of a whole repository stands.
type OnPlatform struct {
	Job      int64
	Mark     string // finds what belongs to it
	Issue    int    // 0: there is none
	Advisory string // address of the private draft with the confidential findings
	Refused  string // why there is none
	Data     []byte // the review, nil: it has ended without one
}

// WholeResults of a job and of those that it goes on with, which come first.
func (s *Store) WholeResults(ctx context.Context, job int64) (found []OnPlatform, err error) {
	rows, err := s.db.QueryContext(ctx, chain+"SELECT wholes.job, mark, issue, advisory, refused, data FROM wholes JOIN chain USING (job) JOIN jobs ON jobs.id = wholes.job "+
		"LEFT JOIN reviews ON reviews.job = wholes.job ORDER BY queued", job)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var one OnPlatform
		if err := rows.Scan(&one.Job, &one.Mark, &one.Issue, &one.Advisory, &one.Refused, &one.Data); err != nil {
			return nil, err
		}
		found = append(found, one)
	}
	return found, rows.Err()
}

// KeepIssue with the findings of a whole repository.
func (s *Store) KeepIssue(ctx context.Context, job int64, issue int) error {
	result, err := s.db.ExecContext(ctx, "UPDATE wholes SET issue = ? WHERE job = ?", issue, job)
	return changed(result, err, ErrUnknown)
}

// KeepAdvisory with the confidential ones, or why there is none.
func (s *Store) KeepAdvisory(ctx context.Context, job int64, advisory, refused string) error {
	result, err := s.db.ExecContext(ctx, "UPDATE wholes SET advisory = ?, refused = ? WHERE job = ?", advisory, refused, job)
	return changed(result, err, ErrUnknown)
}

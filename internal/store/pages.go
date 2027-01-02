package store

// @relation(REV-040, REV-048, scope=file)

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"
)

// Row of a job as people see it, with its review and what stands on the platform.
type Row struct {
	Listed
	RepositoryID int64
	Title        string
	Target       string
	Deep         bool
	Requested    bool
	Created      time.Time
	Batched      time.Time // zero: without batches
	Attempts     int
	Begun        bool
	Progress     string // as JSON
	Model        string
	At           time.Time // of the review, or when the job was added
	Verdict      string    // empty: there is no review
	Findings     int
	IsWritten    bool // the review stands in the pull request, also while it waits to be written again
}

const rowColumns = "SELECT jobs.id, name, jobs.number, head, jobs.state, jobs.reason, jobs.ready, " +
	"(SELECT COALESCE(SUM(cost), 0) FROM spending WHERE job = jobs.id), COALESCE(lines, 0), COALESCE(posts.state, ''), COALESCE(posts.reason, ''), " +
	"jobs.repository, title, target, deep, requested, created, batched, jobs.attempts, " + begun + ", progress, COALESCE(reviews.model, jobs.model), COALESCE(at, created), " +
	"COALESCE(json_extract(data, '$.verdict'), ''), COALESCE(findings, 0), COALESCE(posts.state = 'done' OR verdict <> '', 0) " +
	"FROM jobs JOIN repositories ON repositories.id = jobs.repository LEFT JOIN reviews ON reviews.job = jobs.id LEFT JOIN posts ON posts.job = jobs.id "

func (s *Store) rows(ctx context.Context, which string, values ...any) (found []Row, err error) {
	// "which" is one of the texts in this file, never something from outside.
	rows, err := s.db.QueryContext(ctx, rowColumns+which, values...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var one Row
		var ready, created, batched, at int64
		if err := rows.Scan(&one.ID, &one.Repository, &one.Number, &one.Head, &one.State, &one.Reason, &ready, &one.Cost, &one.Lines, &one.Post, &one.PostReason,
			&one.RepositoryID, &one.Title, &one.Target, &one.Deep, &one.Requested, &created, &batched, &one.Attempts, &one.Begun, &one.Progress, &one.Model, &at,
			&one.Verdict, &one.Findings, &one.IsWritten); err != nil {
			return nil, err
		}
		one.Ready, one.Created, one.At = time.UnixMilli(ready), time.UnixMilli(created), time.UnixMilli(at)
		if batched > 0 {
			one.Batched = time.UnixMilli(batched)
		}
		found = append(found, one)
	}
	return found, rows.Err()
}

// Queue has what runs or waits, in the order in which it will probably start.
func (s *Store) Queue(ctx context.Context) ([]Row, error) {
	return s.rows(ctx, "WHERE jobs.state IN ('running', 'waiting') ORDER BY jobs.state <> 'running', jobs.ready, queued LIMIT 200")
}

// Row of one job, or ErrUnknown.
func (s *Store) Row(ctx context.Context, job int64) (Row, error) {
	found, err := s.rows(ctx, "WHERE jobs.id = ?", job)
	if err != nil || len(found) == 0 {
		return Row{}, errors.Join(err, ErrUnknown)
	}
	return found[0], nil
}

// Ended jobs, the newest first: only those with an ID below before, 0: all, and in these repositories, nil: in all, and of this
// pull request, -1: of all.
func (s *Store) Ended(ctx context.Context, before int64, among []int64, number, count int) ([]Row, error) {
	if before <= 0 {
		before = 1 << 62
	}
	list := sql.NullString{}
	if among != nil {
		data, err := json.Marshal(among)
		if err != nil {
			return nil, err
		}
		list = sql.NullString{String: string(data), Valid: true}
	}
	return s.rows(ctx, "WHERE jobs.state NOT IN ('before', 'offered', 'running', 'waiting') AND jobs.id < ?1 AND (?2 IS NULL OR jobs.repository IN (SELECT value FROM json_each(?2))) "+
		"AND (?3 < 0 OR jobs.number = ?3) ORDER BY jobs.id DESC LIMIT ?4", before, list, number, count)
}

// Current is the newest job of a pull request or whole repository, with what its newest review says.
type Current struct {
	Job        int64
	Repository string
	Number     int
	Title      string
	State      string
	Reason     string
	Review     int64 // the job of that review, 0: there is none
	Verdict    string
	Post       string
	PostReason string
	Written    string // the verdict as it stands in the pull request, or empty
	Pending    int    // findings that are open there
	Refused    string // why there is no private draft
}

// Currents from since or later, the newest job first.
//
// @relation(REV-950, scope=function)
func (s *Store) Currents(ctx context.Context, since time.Time) (found []Current, err error) {
	rows, err := s.db.QueryContext(ctx, `WITH newest AS (SELECT MAX(queued) AS job, MAX(IIF(reviews.job IS NULL, NULL, queued)) AS review
    FROM jobs LEFT JOIN reviews ON reviews.job = jobs.id WHERE state <> 'before' GROUP BY repository, number)
SELECT last.id, name, last.number, last.title, last.state, last.reason, COALESCE(reviews.job, 0), COALESCE(json_extract(data, '$.verdict'), ''),
    COALESCE(posts.state, ''), COALESCE(posts.reason, ''), COALESCE(posts.verdict, ''), COALESCE(pending, 0), COALESCE(refused, '')
FROM newest JOIN jobs AS last ON last.queued = newest.job JOIN repositories ON repositories.id = last.repository
LEFT JOIN jobs AS reviewed ON reviewed.queued = newest.review LEFT JOIN reviews ON reviews.job = reviewed.id
LEFT JOIN posts ON posts.job = reviews.job LEFT JOIN wholes ON wholes.job = reviews.job
WHERE MAX(last.created, COALESCE(reviews.at, 0)) >= ? AND key IS NOT NULL ORDER BY last.queued DESC LIMIT 1000`, millis(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var one Current
		if err := rows.Scan(&one.Job, &one.Repository, &one.Number, &one.Title, &one.State, &one.Reason, &one.Review, &one.Verdict, &one.Post, &one.PostReason,
			&one.Written, &one.Pending, &one.Refused); err != nil {
			return nil, err
		}
		found = append(found, one)
	}
	return found, rows.Err()
}

// Levels says how many findings of which severity the reviews of these jobs have. Remarks count as clean_code.
//
// @relation(REV-953, scope=function)
func (s *Store) Levels(ctx context.Context, jobs []int64) (map[int64]map[string]int, error) {
	list, err := json.Marshal(append([]int64{}, jobs...))
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT job, COALESCE(IIF(json_extract(finding.value, '$.kind') = 'defect', json_extract(finding.value, '$.severity'), 'clean_code'), ''), "+
		"COUNT(*) FROM reviews, json_each(data, '$.findings') AS finding WHERE finding.type = 'object' AND job IN (SELECT value FROM json_each(?)) GROUP BY 1, 2", string(list))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := map[int64]map[string]int{}
	for rows.Next() {
		var job int64
		var level string
		var count int
		if err := rows.Scan(&job, &level, &count); err != nil {
			return nil, err
		}
		if found[job] == nil {
			found[job] = map[string]int{}
		}
		found[job][level] = count
	}
	return found, rows.Err()
}

// Total of a repository.
type Total struct {
	Name           string
	Reviews, Pulls int
	Cost, Recent   Money // Recent: from some day on
}

// Totals of every repository that has ever had a job, by its ID.
func (s *Store) Totals(ctx context.Context, since time.Time) (map[int64]Total, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT jobs.repository, name, COUNT(reviews.job), COUNT(DISTINCT IIF(reviews.job AND jobs.number, jobs.number, NULL)), "+
		"COALESCE(SUM(paid.cost), 0), COALESCE(SUM(paid.recent), 0) FROM jobs JOIN repositories ON repositories.id = jobs.repository LEFT JOIN reviews ON reviews.job = jobs.id "+
		"LEFT JOIN (SELECT job, SUM(cost) AS cost, SUM(IIF(at >= ?, cost, 0)) AS recent FROM spending GROUP BY job) AS paid ON paid.job = jobs.id GROUP BY jobs.repository", millis(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := map[int64]Total{}
	for rows.Next() {
		var id int64
		var one Total
		if err := rows.Scan(&id, &one.Name, &one.Reviews, &one.Pulls, &one.Cost, &one.Recent); err != nil {
			return nil, err
		}
		found[id] = one
	}
	return found, rows.Err()
}

// Run is what one command or automatic review has cost with one model.
type Run struct {
	Command string // empty for automatic reviews, "whole" or "whole deep" for those of the whole repository
	Author  string // empty: nobody is recorded. "web page" and "access token" are no accounts
	ID      int64  // the same for all models of one run
	Model   string // empty: it needed none
	Cost    Money
}

// Who has ordered something that did not come with a comment.
const (
	WebPage     = "web page"
	AccessToken = "access token"
)

// Runs of a repository.
//
// @relation(REV-048, scope=function)
func (s *Store) Runs(ctx context.Context, repository int64) (found []Run, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT IIF(number = 0, 'whole', IIF(requested, 'review', '')) || IIF(requested AND deep, ' deep', '') || IIF(requested AND force, ' force', ''),
    CASE WHEN jobs.payer <> '' THEN ?2 WHEN author IS NOT NULL THEN author WHEN requested THEN ?3 ELSE '' END, jobs.id, spending.model, SUM(cost)
FROM spending JOIN jobs ON jobs.id = job LEFT JOIN commands ON jobs.comment <> 0 AND commands.repository = jobs.repository AND commands.comment = jobs.comment
WHERE jobs.repository = ?1 GROUP BY jobs.id, spending.model
UNION ALL SELECT command, author, -comment, '', 0 FROM commands WHERE repository = ?1 AND command <> ''
    AND NOT EXISTS (SELECT 1 FROM jobs JOIN spending ON job = jobs.id WHERE jobs.repository = ?1 AND jobs.comment = commands.comment)`, repository, AccessToken, WebPage)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var one Run
		if err := rows.Scan(&one.Command, &one.Author, &one.ID, &one.Model, &one.Cost); err != nil {
			return nil, err
		}
		found = append(found, one)
	}
	return found, rows.Err()
}

// Payment for one request to the model.
type Payment struct {
	At            time.Time
	Repository    int64
	Name          string
	Model         string
	Cost          Money
	Input, Output int64
}

// Payments from since on, in the order of time.
func (s *Store) Payments(ctx context.Context, since time.Time) (found []Payment, err error) {
	rows, err := s.db.QueryContext(ctx, "SELECT at, jobs.repository, name, spending.model, cost, input, output FROM spending JOIN jobs ON jobs.id = job "+
		"JOIN repositories ON repositories.id = jobs.repository WHERE at >= ? ORDER BY at, spending.rowid", millis(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var one Payment
		var at int64
		if err := rows.Scan(&at, &one.Repository, &one.Name, &one.Model, &one.Cost, &one.Input, &one.Output); err != nil {
			return nil, err
		}
		one.At = time.UnixMilli(at)
		found = append(found, one)
	}
	return found, rows.Err()
}

// ReviewData of a job as the engine wrote it, with the guide, or ErrUnknown.
func (s *Store) ReviewData(ctx context.Context, job int64) (data []byte, guide string, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT data, COALESCE(guide, '') FROM reviews LEFT JOIN posts ON posts.job = reviews.job WHERE reviews.job = ?", job).Scan(&data, &guide)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrUnknown
	}
	return data, guide, err
}

// LastWhole is the newest review of a whole repository, in any state, or 0. rest: the one that somebody can continue, or 0.
func (s *Store) LastWhole(ctx context.Context, repository int64) (last, rest int64, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT COALESCE((SELECT id FROM jobs WHERE repository = ?1 AND number = 0 ORDER BY queued DESC LIMIT 1), 0), COALESCE(("+
		"SELECT id FROM (SELECT id, queued FROM jobs JOIN wholes ON job = id WHERE repository = ?1 AND number = 0 "+
		"AND EXISTS (SELECT 1 FROM parts WHERE job = id AND parts.state = 'done') ORDER BY queued DESC LIMIT 1) AS newest "+
		"WHERE EXISTS (SELECT 1 FROM parts WHERE job = newest.id AND state <> 'done') OR NOT EXISTS (SELECT 1 FROM reviews WHERE job = newest.id "+
		"OR job IN (SELECT next.job FROM wholes AS next WHERE next.continues = newest.id))), 0)", repository).Scan(&last, &rest)
	return last, rest, err
}

// State changes with everything that the service writes. So nobody has to read anything to see that.
//
// @relation(REV-092, scope=function)
func (s *Store) State() string {
	state := ""
	for _, name := range []string{s.path, s.path + "-wal"} { // without the second file, it is as if it were empty
		if about, err := os.Stat(name); err == nil {
			state += fmt.Sprintf("%d-%d ", about.ModTime().UnixNano(), about.Size())
		}
	}
	return state
}

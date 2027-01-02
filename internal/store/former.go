package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// formerVersion is the only layout of the earlier service, written in Python, that TakeOver knows: its last one.
const formerVersion = 15

// tookOver is the sign of life that says when TakeOver was done.
const tookOver = "earlier version taken over"

// notFinished is why a review ends that the earlier service had not finished. Its answers so far do not fit any more.
const notFinished = "the service was replaced in between, so order it again"

// Taken over from the earlier service.
type Taken struct {
	Done    bool // false: that was done before, or there is nothing
	Jobs    int
	Dollars float64
	Gone    []string // repositories that the service cannot reach any more. What belongs to them is left out
}

// former is what the earlier service has left behind: reviews and costs in its database, and what people have chosen on the
// web page as files in a folder.
type former struct {
	old     *sql.DB
	tx      *sql.Tx
	folder  string
	numbers map[string]int64 // of the repositories here, by their names there in lower case
	taken   Taken
}

// TakeOver what an earlier service has left behind, once and as a whole or not at all. The file path is only read, so a way back
// remains. The repositories of the platform have to be known already. Access tokens are not taken over: they were bound to names,
// and not to numbers.
//
// @relation(REV-903, REV-904, scope=function)
func (s *Store) TakeOver(ctx context.Context, path, folder, platform string, now time.Time) (Taken, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return Taken{}, nil
	} else if err != nil {
		return Taken{}, err
	}
	old, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Opaque: url.PathEscape(path), RawQuery: "mode=ro&_pragma=busy_timeout(20000)"}).String())
	if err != nil {
		return Taken{}, err
	}
	defer old.Close()
	f := former{old: old, folder: folder, numbers: map[string]int64{}}
	err = s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var isDone, isUsed bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM signs WHERE name = ?), EXISTS (SELECT 1 FROM jobs)", tookOver).Scan(&isDone, &isUsed); err != nil || isDone {
			return err
		}
		if isUsed { // the numbers of the jobs would collide
			return errors.New("there are reviews here already, so those of the earlier version cannot be taken over")
		}
		f.tx = tx
		if err := f.all(ctx, platform); err != nil {
			return err
		}
		f.taken.Done = true
		_, err := tx.ExecContext(ctx, "INSERT INTO signs (name, at) VALUES (?, ?)", tookOver, millis(now))
		return err
	})
	if err != nil {
		return Taken{}, fmt.Errorf("the data of the earlier version: %w", err)
	}
	return f.taken, nil
}

// HasTakenOver says whether TakeOver was done.
func (s *Store) HasTakenOver(ctx context.Context) (done bool, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM signs WHERE name = ?)", tookOver).Scan(&done)
	return done, err
}

func (f *former) all(ctx context.Context, platform string) error {
	var version int
	if err := f.old.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version != formerVersion {
		return fmt.Errorf("its database has the version %d, and only %d can be taken over. Start its last release once, or move the file away to begin without it",
			version, formerVersion)
	}
	if err := f.repositories(ctx, platform); err != nil {
		return err
	}
	for _, one := range []struct {
		what, from, into string
		change           func([]any) []any
	}{
		{"jobs", `SELECT repository, id, number, head, target, title, description,
    -- A commit has one automatic job. With another spelling of the repository, there could be two.
    requested OR EXISTS (SELECT 1 FROM jobs AS other WHERE lower(other.repository) = lower(jobs.repository) AND other.repository <> jobs.repository
        AND other.number = jobs.number AND other.head = jobs.head AND other.requested = 0 AND other.id < jobs.id), force, deep, author_group, COALESCE(comment, 0),
    CASE WHEN state NOT IN ('offered', 'waiting', 'running', 'batch') THEN state WHEN number = 0 THEN 'skipped' ELSE 'waiting' END,
    IIF(number = 0 AND state IN ('offered', 'waiting', 'running', 'batch'), ?1, reason),
    CAST(created * 1000 AS INTEGER), id, CAST(ready_at * 1000 AS INTEGER), model,
    COALESCE((SELECT json_extract(data, '$.base') FROM reviews WHERE job = jobs.id), base), unread FROM jobs ORDER BY id`,
			"INSERT INTO jobs (repository, id, number, head, target, title, body, requested, force, deep, author_group, comment, state, reason, created, queued, ready, model, base, unread) " +
				"VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)", nil},
		{"reviews", "SELECT repository, job, json_array_length(data, '$.findings'), reviews.model, lines, CAST(at * 1000 AS INTEGER), CAST(data AS BLOB), text FROM reviews JOIN jobs ON jobs.id = job",
			"INSERT INTO reviews (job, findings, model, lines, at, data, text, settings) VALUES (?, ?, ?, ?, ?, ?, ?, '{}')", noRepository},
		{"posts", `SELECT repository, posts.job, IIF(posts.state IN ('waiting', 'done', 'superseded', 'failed'), posts.state, 'skipped'), posts.reason, CAST(posts.ready_at * 1000 AS INTEGER), posts.attempts, COALESCE(guide, ''), COALESCE(posts.comment, 0),
    verdict, pending, NULLIF(conversations, '') FROM posts JOIN jobs ON jobs.id = posts.job JOIN reviews ON reviews.job = posts.job`,
			"INSERT INTO posts (job, state, reason, ready, attempts, guide, comment, verdict, pending, conversations) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)", noRepository},
		{"checks", "SELECT repository, job, run, shown FROM checks JOIN jobs ON jobs.id = job", "INSERT INTO checks (job, run, shown) VALUES (?, ?, ?)", noRepository},
		{"commands", "SELECT repository, comment, CAST(at * 1000 AS INTEGER), command, author FROM commands", "INSERT INTO commands (repository, comment, at, command, author) VALUES (?, ?, ?, ?, ?)", nil},
		{"notes", "SELECT repository, number, text, CAST(ready_at * 1000 AS INTEGER), attempts FROM notes ORDER BY id", "INSERT INTO notes (repository, number, text, ready, attempts) VALUES (?, ?, ?, ?, ?)", nil},
		{"whole repositories", `SELECT repository, job, left_out, mark, batch, CAST(COALESCE(finish_by, 0) * 1000 AS INTEGER),
    IIF(ended = '' AND state <> 'done', ?1, ended), continues, issue, advisory, refused FROM whole_reviews JOIN jobs ON jobs.id = job ORDER BY job`,
			"INSERT INTO wholes (job, left_out, mark, batch, finish_by, ended, continues, issue, advisory, refused) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)", noRepository},
		// Nobody waits for their answers any more, but they cost money all the same.
		{"batches", `SELECT repository, batch, job, model, MAX(10000, CAST(estimate * 1000000 AS INTEGER)) FROM (
    SELECT id AS batch, job FROM cancelled_batches UNION SELECT json_extract(data, '$.batch'), job FROM conversations) JOIN jobs ON jobs.id = job
    WHERE batch <> '' AND model <> ''`, "INSERT INTO batches (batch, job, model, most, payer, taken_back) VALUES (?, ?, ?, ?, '', 1)", noRepository},
		{"parts", "SELECT repository, job, parts.number, lines, files, IIF(data IS NULL, 'left', 'done'), 0, CAST(data AS BLOB) FROM parts JOIN jobs ON jobs.id = job",
			"INSERT INTO parts (job, number, lines, files, state, estimate, data) VALUES (?, ?, ?, ?, ?, ?, ?)", noRepository},
	} {
		count, err := f.copy(ctx, one.from, one.into, one.change)
		if err != nil {
			return fmt.Errorf("%s: %w", one.what, err)
		}
		if one.what == "jobs" {
			f.taken.Jobs = count
		}
	}
	if err := f.spending(ctx); err != nil {
		return fmt.Errorf("costs: %w", err)
	}
	return f.choices(ctx)
}

func noRepository(row []any) []any { return row[1:] }

// repositories get their numbers here by their names, which the platform has just confirmed. What is known of them stays, so that
// open pull requests are not taken for new ones, and no comment is read twice. The earlier service has forgotten those that were
// deactivated, but not their jobs and costs.
func (f *former) repositories(ctx context.Context, platform string) error {
	rows, err := f.old.QueryContext(ctx, "SELECT name, CAST(first_seen * 1000 AS INTEGER), comments_until, 1 FROM repositories "+
		"UNION ALL SELECT MIN(repository), CAST(MIN(created) * 1000 AS INTEGER), '', 0 FROM jobs WHERE lower(repository) NOT IN (SELECT lower(name) FROM repositories) GROUP BY lower(repository) ORDER BY name")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name, until string
		var seen, id int64
		var looked bool
		if err := rows.Scan(&name, &seen, &until, &looked); err != nil {
			return err
		}
		err := f.tx.QueryRowContext(ctx, "UPDATE repositories SET first_seen = ?, comments_until = ?, looked = ? WHERE platform = ? AND key = ? AND installed = 1 RETURNING id",
			seen, until, looked, platform, strings.ToLower(name)).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			f.taken.Gone = append(f.taken.Gone, name)
			continue
		} else if err != nil {
			return err
		}
		f.numbers[strings.ToLower(name)] = id // the spelling can have changed
	}
	return rows.Err()
}

// copy rows whose first value is the name of their repository. Those of unknown ones are left out.
func (f *former) copy(ctx context.Context, from, into string, change func([]any) []any) (count int, err error) {
	var values []any
	if strings.Contains(from, "?1") {
		values = []any{notFinished}
	}
	rows, err := f.old.QueryContext(ctx, from, values...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return 0, err
	}
	insert, err := f.tx.PrepareContext(ctx, into)
	if err != nil {
		return 0, err
	}
	defer insert.Close()
	for rows.Next() {
		row, places := make([]any, len(columns)), make([]any, len(columns))
		for i := range row {
			places[i] = &row[i]
		}
		if err := rows.Scan(places...); err != nil {
			return 0, err
		}
		name, _ := row[0].(string)
		number, known := f.numbers[strings.ToLower(name)]
		if !known {
			continue
		}
		if row[0] = number; change != nil {
			row = change(row)
		}
		if _, err := insert.ExecContext(ctx, row...); err != nil {
			return 0, err
		}
		count++
	}
	return count, rows.Err()
}

// spending one after the other, so that the windows of the limits come out as they are.
//
// @relation(REV-013, scope=function)
func (f *former) spending(ctx context.Context) error {
	rows, err := f.old.QueryContext(ctx, "SELECT repository, job, CAST(at * 1000 AS INTEGER), spending.model, input + cache_write + cache_read, output, dollars "+
		"FROM spending JOIN jobs ON jobs.id = job ORDER BY at, spending.rowid")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var job, at int64
		var by Used
		var dollars float64
		if err := rows.Scan(&name, &job, &at, &by.Model, &by.Input, &by.Output, &dollars); err != nil {
			return err
		}
		if _, known := f.numbers[strings.ToLower(name)]; !known {
			continue
		}
		if dollars < 0 || dollars > math.MaxInt32 || math.IsNaN(dollars) {
			return fmt.Errorf("job %d has cost %f $", job, dollars)
		}
		if err := spend(ctx, f.tx, job, sql.NullString{Valid: true}, by, Money(math.Ceil(dollars*float64(Dollar)-1e-6)), time.UnixMilli(at)); err != nil {
			return err
		}
		f.taken.Dollars += dollars
	}
	return rows.Err()
}

// choices of people on the web page, and which accounts the names in the settings belong to. Without them, a repository that
// somebody has paused would cost money again, and whoever has taken over a name would get its rights.
//
// @relation(REV-049, REV-086, REV-125, scope=function)
func (f *former) choices(ctx context.Context) error {
	files, err := os.ReadDir(f.folder)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	for _, file := range files {
		kind, quoted, _ := strings.Cut(file.Name(), "-")
		name, err := url.PathUnescape(quoted)
		if err != nil || !file.Type().IsRegular() {
			continue
		}
		if kind == "account" || kind == "blocked" {
			if err := f.account(ctx, kind, file.Name(), name); err != nil {
				return err
			}
			continue
		}
		if kind != "pause" && kind != "active" {
			continue
		}
		about, err := file.Info()
		if err != nil {
			return err
		}
		at := millis(about.ModTime())
		query, values := "UPDATE repositories SET paused = ? WHERE key = ? AND installed = 1", []any{at}
		if kind == "active" {
			state, err := os.ReadFile(filepath.Join(f.folder, file.Name()))
			if err != nil {
				return err
			}
			choice, hasEnded := strings.CutSuffix(string(state), " ended")
			if choice != Publish && choice != Quiet {
				continue
			}
			if !hasEnded {
				at = 0
			}
			query, values = "UPDATE repositories SET choice = ?, ended = ? WHERE key = ? AND installed = 1", []any{choice, at}
		}
		if _, err := f.tx.ExecContext(ctx, query, append(values, strings.ToLower(name))...); err != nil {
			return err
		}
	}
	return nil
}

// account whose number belongs to a name. That of a blocked one stands behind the name, and otherwise in the file.
func (f *former) account(ctx context.Context, kind, file, name string) error {
	query, text := "INSERT INTO blocked (name, number) VALUES (?, ?) ON CONFLICT DO NOTHING", ""
	if kind == "account" {
		content, err := os.ReadFile(filepath.Join(f.folder, file))
		if err != nil {
			return err
		}
		query, text = "INSERT INTO accounts (name, number) VALUES (?, ?) ON CONFLICT DO NOTHING", strings.TrimSpace(string(content))
	} else if place := strings.LastIndex(name, "-"); place >= 0 {
		name, text = name[:place], name[place+1:]
	}
	number, err := strconv.ParseInt(text, 10, 64)
	if err != nil || number <= 0 || name == "" {
		return fmt.Errorf("the file %q has no number of an account", file)
	}
	_, err = f.tx.ExecContext(ctx, query, name, number)
	return err
}

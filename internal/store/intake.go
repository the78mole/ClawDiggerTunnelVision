package store

// @relation(REV-002, REV-009, REV-022, scope=file)

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Seen is what the queue knows of the newest job of a pull request.
type Seen struct {
	ID        int64
	Head      string
	State     string
	Reason    string
	Requested bool
	Force     bool
	Deep      bool
}

// Looked says whether the pull requests that were open at the start are left out already.
func (s *Store) Looked(ctx context.Context, repository int64) (looked bool, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT looked FROM repositories WHERE id = ?", repository).Scan(&looked)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrUnknown
	}
	return looked, err
}

// FirstLook leaves these pull requests out, or the start would review everything that is open at once. What has begun
// before the repository was deactivated is finished.
//
// @relation(REV-128, scope=function)
func (s *Store) FirstLook(ctx context.Context, repository int64, open []Order, now time.Time) error {
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		for _, order := range open {
			latest, err := latest(ctx, tx, repository, order.Number)
			if err != nil {
				return err
			}
			if latest != nil && (latest.State == "waiting" || latest.State == "running") {
				continue
			}
			order.Repository = repository
			order.Requested = latest != nil // also if this commit had a job before the repository was deactivated
			var id int64
			if err := insert(ctx, tx, order, "before", "was open before the service started", now).Scan(&id); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, "UPDATE repositories SET looked = 1, anew = 0 WHERE id = ?", repository)
		return err
	})
}

// Forget what was seen of a repository. The next look then counts as the first one.
func (s *Store) Forget(ctx context.Context, repository int64) error {
	_, err := s.db.ExecContext(ctx, "UPDATE repositories SET looked = 0, comments_until = '' WHERE id = ?", repository)
	return err
}

// Latest job of a pull request, or nil.
func (s *Store) Latest(ctx context.Context, repository int64, number int) (*Seen, error) {
	return latest(ctx, s.db, repository, number)
}

func latest(ctx context.Context, db querier, repository int64, number int) (*Seen, error) {
	found := &Seen{}
	err := db.QueryRowContext(ctx, "SELECT id, head, state, reason, requested, force, deep FROM jobs WHERE repository = ? AND number = ? "+
		"ORDER BY queued DESC LIMIT 1", repository, number).Scan(&found.ID, &found.Head, &found.State, &found.Reason, &found.Requested,
		&found.Force, &found.Deep)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return found, err
}

// Resume lets a job that was skipped wait again. Nothing happens if it is in another state now.
func (s *Store) Resume(ctx context.Context, job int64, ready time.Time) error {
	_, err := s.db.ExecContext(ctx, "UPDATE jobs SET state = 'waiting', reason = '', queued = "+nextInQueue+", ready = ? "+
		"WHERE id = ? AND state = 'skipped'", millis(ready), job)
	return err
}

// DropWaiting ends the waiting jobs of all pull requests that are not open any more, and gives their numbers. What a
// person has asked for stays, and also a review that has begun and only waits for its next attempt.
//
// @relation(REV-045, scope=function)
func (s *Store) DropWaiting(ctx context.Context, repository int64, open []int, reason string) ([]int, error) {
	if open == nil {
		open = []int{}
	}
	list, err := json.Marshal(open)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, "UPDATE jobs SET state = 'skipped', reason = ? WHERE repository = ? AND number > 0 "+
		"AND state = 'waiting' AND NOT requested AND number NOT IN (SELECT value FROM json_each(?)) AND NOT "+begun+" RETURNING number",
		reason, repository, string(list))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := []int{}
	for rows.Next() {
		var number int
		if err := rows.Scan(&number); err != nil {
			return nil, err
		}
		found = append(found, number)
	}
	return found, rows.Err()
}

// Hurry lets a review go on at once that has begun and waits, so the answers that are paid already are kept. false: there is
// nothing to go on with. order has who wants it. With a budget, its payer takes the review over and pays for the rest, which
// has to fit: otherwise nothing changes, and the error is OverBudget.
func (s *Store) Hurry(ctx context.Context, job int64, order Order, budget *Budget, now time.Time) (going bool, err error) {
	err = s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, "UPDATE jobs SET requested = 1, ready = ?, comment = ?, payer = ?, way = ?, force = MAX(force, ?) "+
			"WHERE id = ? AND state = 'waiting' AND "+begun, millis(now), order.Comment, order.Payer, order.Way, order.Force, job)
		if err := changed(result, err, ErrUnknown); errors.Is(err, ErrUnknown) {
			return nil
		} else if err != nil {
			return err
		}
		going = true
		if budget == nil {
			return nil
		}
		var rest Money
		if err := tx.QueryRowContext(ctx, "SELECT "+restOfJob+" FROM jobs WHERE id = ?", job).Scan(&rest); err != nil {
			return err
		}
		if has, err := left(ctx, tx, *budget, now, job); err != nil {
			return err
		} else if rest > has {
			return &OverBudget{rest, max(0, has)}
		}
		return nil
	})
	return going && err == nil, err
}

// Shorten the wait for further pushes. Waits for a limit or another attempt have a reason and stay. Without answered,
// nothing changes. later: a review still waits for longer than until ready.
//
// @relation(REV-071, scope=function)
func (s *Store) Shorten(ctx context.Context, repository int64, number int, ready time.Time, answered bool) (later bool, err error) {
	const waits = " WHERE repository = ?2 AND number = ?3 AND state = 'waiting' AND reason = '' AND NOT requested AND ready > ?1"
	if answered {
		_, err := s.db.ExecContext(ctx, "UPDATE jobs SET ready = ?1"+waits, millis(ready), repository, number)
		return false, err
	}
	err = s.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM jobs"+waits+")", millis(ready), repository, number).Scan(&later)
	return later, err
}

// CommentsUntil is the time of the last comment that was read, empty: none was read yet.
func (s *Store) CommentsUntil(ctx context.Context, repository int64) (until string, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT comments_until FROM repositories WHERE id = ?", repository).Scan(&until)
	return until, err
}

// SetCommentsUntil remembers it.
func (s *Store) SetCommentsUntil(ctx context.Context, repository int64, until string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE repositories SET comments_until = ? WHERE id = ?", until, repository)
	return err
}

// CommandDone says whether the command in this comment was carried out or refused.
func (s *Store) CommandDone(ctx context.Context, repository, comment int64) (done bool, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM commands WHERE repository = ? AND comment = ?)", repository, comment).Scan(&done)
	return done, err
}

// FinishCommand remembers a command together with its answer, if there is one. command and author are empty if it was
// refused.
func (s *Store) FinishCommand(ctx context.Context, repository, comment int64, number int, command, author, answer string, now time.Time) error {
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO commands (repository, comment, at, command, author) VALUES (?, ?, ?, ?, ?) "+
			"ON CONFLICT DO NOTHING", repository, comment, millis(now), command, author); err != nil {
			return err
		}
		if answer == "" {
			return nil
		}
		return addNote(ctx, tx, repository, number, answer, now)
	})
}

// NoteMark begins the hidden first line of a note. It shows whether the note already stands in the pull request.
const NoteMark = "<!-- clawdigger:note:"

// Note is a short answer that waits to be written into a pull request.
type Note struct {
	ID           int64
	RepositoryID int64
	Repository   string // the name that it has now
	Number       int
	Text         string
	Attempts     int
}

func addNote(ctx context.Context, tx *sql.Tx, repository int64, number int, text string, now time.Time) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO notes (repository, number, text, ready) VALUES (?, ?, ?, ?)", repository, number,
		NoteMark+rand.Text()+" -->\n"+text, millis(now))
	return err
}

// AddNote for a pull request.
func (s *Store) AddNote(ctx context.Context, repository int64, number int, text string, now time.Time) error {
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error { return addNote(ctx, tx, repository, number, text, now) })
}

// NextNote that is ready, or nil. Those of a repository whose name somebody else has now would reach the wrong people, so
// they never come.
func (s *Store) NextNote(ctx context.Context, platform string, now time.Time) (*Note, error) {
	found := &Note{}
	err := s.db.QueryRowContext(ctx, "SELECT notes.id, repository, name, notes.number, text, attempts FROM notes JOIN repositories "+
		"ON repositories.id = repository WHERE ready <= ? AND platform = ? AND key IS NOT NULL ORDER BY notes.id LIMIT 1",
		millis(now), platform).Scan(&found.ID, &found.RepositoryID, &found.Repository, &found.Number, &found.Text, &found.Attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return found, err
}

// PostponeNote after a failure.
func (s *Store) PostponeNote(ctx context.Context, note int64, ready time.Time) error {
	_, err := s.db.ExecContext(ctx, "UPDATE notes SET ready = ?, attempts = attempts + 1 WHERE id = ?", millis(ready), note)
	return err
}

// RemoveNote that was written, or that nobody can write.
func (s *Store) RemoveNote(ctx context.Context, note int64) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM notes WHERE id = ?", note)
	return err
}

// GiveUpNote that could not be written. Nobody has read it, so the next one about a limit is news again.
func (s *Store) GiveUpNote(ctx context.Context, note Note) error {
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM notes WHERE id = ?", note.ID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM told WHERE repository = ? AND number = ?", note.RepositoryID, note.Number)
		return err
	})
}

// Texts are the translations into a language that are known.
func (s *Store) Texts(ctx context.Context, language string) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT text, translation FROM texts WHERE language = ?", language)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := map[string]string{}
	for rows.Next() {
		var text, translation string
		if err := rows.Scan(&text, &translation); err != nil {
			return nil, err
		}
		found[text] = translation
	}
	return found, rows.Err()
}

// KeepTexts that a model has translated.
func (s *Store) KeepTexts(ctx context.Context, language string, translated map[string]string) error {
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		for text, translation := range translated {
			if _, err := tx.ExecContext(ctx, "INSERT INTO texts (language, text, translation) VALUES (?, ?, ?) ON CONFLICT DO UPDATE SET translation = excluded.translation",
				language, text, translation); err != nil {
				return err
			}
		}
		return nil
	})
}

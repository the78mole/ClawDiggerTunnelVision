package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/repository"
)

// What a person has chosen for an active repository: reviews also in the pull requests, or only on the web page.
const (
	Publish = "publish"
	Quiet   = "quiet"
)

// Known repository.
type Known struct {
	ID int64
	platform.Installed
	Access bool      // whether this service has access
	Choice string    // Publish or Quiet, empty: nobody has ever activated it
	Ended  time.Time // zero: it is active, if there is a choice
	Paused time.Time // zero: it is not
	Anew   bool
}

// IsActive because of the choice of a person.
func (k Known) IsActive() bool { return k.Choice != "" && k.Ended.IsZero() }

// KeepInstalled replaces the list of the repositories to which this service has access. url is that of the platform. Of the
// accounts that are unclear now, those that are not in found stay as they were.
func (s *Store) KeepInstalled(ctx context.Context, url string, found []platform.Installed, now time.Time, unclear ...string) error {
	for _, one := range found {
		if url == "" || one.Number <= 0 || !repository.Valid(one.Name) {
			return fmt.Errorf("no repository: %+v", one)
		}
	}
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		others, values := "", []any{url}
		for _, account := range unclear {
			start := strings.ToLower(account) + "/"
			others += " AND (key IS NULL OR substr(key, 1, ?) <> ?)"
			values = append(values, len(start), start)
		}
		if _, err := tx.ExecContext(ctx, "UPDATE repositories SET installed = 0 WHERE platform = ?"+others, values...); err != nil {
			return err
		}
		for _, one := range found {
			id, _, err := seeIn(ctx, tx, url, one.Number, one.Name, now)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE repositories SET installed = 1, branch = ? WHERE id = ?", one.Branch, id); err != nil {
				return err
			}
		}
		return nil
	})
}

const knownColumns = "SELECT id, number, name, branch, installed, choice, ended, paused, anew FROM repositories WHERE key IS NOT NULL AND platform = ?"

func scanKnown(row interface{ Scan(into ...any) error }) (Known, error) {
	var found Known
	var ended, paused int64
	err := row.Scan(&found.ID, &found.Number, &found.Name, &found.Branch, &found.Access, &found.Choice, &ended, &paused, &found.Anew)
	if ended > 0 {
		found.Ended = time.UnixMilli(ended)
	}
	if paused > 0 {
		found.Paused = time.UnixMilli(paused)
	}
	return found, err
}

// Known gives the repository that has this name now, or ErrUnknown.
func (s *Store) Known(ctx context.Context, platform, name string) (Known, error) {
	found, err := scanKnown(s.db.QueryRowContext(ctx, knownColumns+" AND key = ?", platform, strings.ToLower(name)))
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrUnknown
	}
	return found, err
}

// AllKnown repositories of a platform, by name.
func (s *Store) AllKnown(ctx context.Context, platform string) (all []Known, err error) {
	rows, err := s.db.QueryContext(ctx, knownColumns+" ORDER BY key", platform)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		one, err := scanKnown(rows)
		if err != nil {
			return nil, err
		}
		all = append(all, one)
	}
	return all, rows.Err()
}

// Activate a repository, which then begins anew.
//
// @relation(REV-086, REV-128, scope=function)
func (s *Store) Activate(ctx context.Context, id int64, choice string) error {
	if choice != Publish && choice != Quiet {
		return fmt.Errorf("unknown choice %q", choice)
	}
	return s.change(ctx, id, "choice = ?, ended = 0, paused = 0, anew = 1", choice)
}

// Inactive is the reason of jobs that end because somebody has deactivated their repository.
const Inactive = "the repository is not active any more"

// Deactivate a repository. What has begun is finished, and what only waits ends. Of a whole repository, no other part begins.
func (s *Store) Deactivate(ctx context.Context, id int64, now time.Time) error {
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, "UPDATE repositories SET ended = ? WHERE id = ? AND choice <> '' AND ended = 0", millis(now), id)
		if err := changed(result, err, ErrUnknown); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE jobs SET state = 'skipped', reason = ?, estimate = 0 WHERE repository = ? AND (state = 'offered' OR state = 'waiting' AND NOT "+
			underWay+")", Inactive, id); err != nil {
			return err
		}
		return leaveOpen(ctx, tx, "repository = ? AND state IN ('waiting', 'running')", id, Inactive)
	})
}

// Pause a repository. A pause that has begun already keeps its time.
//
// @relation(REV-049, scope=function)
func (s *Store) Pause(ctx context.Context, id int64, now time.Time) error {
	return s.change(ctx, id, "paused = CASE paused WHEN 0 THEN ? ELSE paused END", millis(now))
}

// EndPause of a repository.
func (s *Store) EndPause(ctx context.Context, id int64) error { return s.change(ctx, id, "paused = 0") }

func (s *Store) change(ctx context.Context, id int64, change string, values ...any) error {
	// "change" is one of the texts in this file, never something from outside.
	result, err := s.db.ExecContext(ctx, "UPDATE repositories SET "+change+" WHERE id = ?", append(values, id)...)
	return changed(result, err, ErrUnknown)
}

// IsBusy says whether something of a repository has begun and is not finished: a review, a batch whose cost is not known, a
// result that waits to be written, or an entry among the checks that says so.
func (s *Store) IsBusy(ctx context.Context, id int64) (busy bool, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM jobs WHERE repository = ?1 AND (state = 'running' OR state = 'waiting' AND "+underWay+
		" OR EXISTS (SELECT 1 FROM batches WHERE job = jobs.id) OR EXISTS (SELECT 1 FROM posts WHERE job = jobs.id AND state = 'waiting') "+
		"OR EXISTS (SELECT 1 FROM checks WHERE job = jobs.id AND "+isOpen+")))", id).Scan(&busy)
	return busy, err
}

// HasOpenChecks says whether an entry among the checks still says that a review waits or runs.
func (s *Store) HasOpenChecks(ctx context.Context, id int64) (open bool, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM jobs JOIN checks ON job = id WHERE repository = ? AND "+isOpen+")", id).Scan(&open)
	return open, err
}

// isOpen chooses entries among the checks that say that something is not finished.
const isOpen = "run > 0 AND json_extract(shown, '$.status') <> 'completed'"

// FirstAccount keeps the number of an account for this name if there is none yet, and gives the one that it has.
func (s *Store) FirstAccount(ctx context.Context, name string, number int64) (kept int64, err error) {
	err = s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO accounts (name, number) VALUES (?, ?) ON CONFLICT DO NOTHING", name, number); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, "SELECT number FROM accounts WHERE name = ?", name).Scan(&kept)
	})
	return kept, err
}

// Account has the number that was kept for a name, or 0.
func (s *Store) Account(ctx context.Context, name string) (number int64, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT number FROM accounts WHERE name = ?", name).Scan(&number)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return number, err
}

// Block keeps that an account has used a blocked name.
func (s *Store) Block(ctx context.Context, name string, number int64) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO blocked (name, number) VALUES (?, ?) ON CONFLICT DO NOTHING", name, number)
	return err
}

// WasBlocked says whether an account has used this blocked name, or is the one for which the name was kept.
func (s *Store) WasBlocked(ctx context.Context, name string, number int64) (blocked bool, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM blocked WHERE name = ?1 AND number = ?2) OR "+
		"EXISTS (SELECT 1 FROM accounts WHERE name = ?1 AND number = ?2)", name, number).Scan(&blocked)
	return blocked, err
}

// Setup is what is known of the settings file of a repository. Without Exists and Pull, a person has to create it.
//
// @relation(REV-087, scope=function)
type Setup struct {
	Exists    bool             `json:"exists"`
	File      string           `json:"file"`      // which one counts
	Overruled string           `json:"overruled"` // a second one, which has no effect
	Unknown   []config.Unknown `json:"unknown"`   // entries that are left out
	Pull      string           `json:"pull"`      // address of the pull request that adds it
	Refused   string           `json:"refused"`   // why there is none
	Removed   bool             `json:"removed"`   // there was a file, so its absence is a decision, and nothing is proposed
}

// Setup of a repository, or nil if nobody has looked yet.
func (s *Store) Setup(ctx context.Context, id int64) (*Setup, error) {
	var data string
	err := s.db.QueryRowContext(ctx, "SELECT data FROM setups WHERE repository = ?", id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // described above
	} else if err != nil {
		return nil, err
	}
	found := &Setup{}
	return found, json.Unmarshal([]byte(data), found)
}

// KeepSetup of a repository.
func (s *Store) KeepSetup(ctx context.Context, id int64, setup Setup) error {
	data, err := json.Marshal(setup)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "INSERT INTO setups (repository, data) VALUES (?, ?) ON CONFLICT DO UPDATE SET data = excluded.data", id, string(data))
	return err
}

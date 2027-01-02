package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/repository"
)

// See a repository under this name. number is the one on its platform, which is the address, such as
// https://github.com. The data belongs to this number, so it stays after a new name, and a repository that takes over the
// name of another one begins without any. id is the number in this database. isNew: it was not known before.
func (s *Store) See(ctx context.Context, platform string, number int64, name string, now time.Time) (id int64, isNew bool, err error) {
	if platform == "" || number <= 0 || !repository.Valid(name) {
		return 0, false, fmt.Errorf("no repository: %q %d %q", platform, number, name)
	}
	err = s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		id, isNew, err = seeIn(ctx, tx, platform, number, name, now)
		return err
	})
	return id, isNew, err
}

func seeIn(ctx context.Context, tx *sql.Tx, platform string, number int64, name string, now time.Time) (id int64, isNew bool, err error) {
	key := strings.ToLower(name)
	if _, err := tx.ExecContext(ctx, "UPDATE repositories SET key = NULL WHERE platform = ? AND key = ? AND number <> ?",
		platform, key, number); err != nil {
		return 0, false, err
	}
	if err := tx.QueryRowContext(ctx, "SELECT NOT EXISTS (SELECT 1 FROM repositories WHERE platform = ? AND number = ?)",
		platform, number).Scan(&isNew); err != nil {
		return 0, false, err
	}
	err = tx.QueryRowContext(ctx, "INSERT INTO repositories (platform, number, name, key, first_seen) VALUES (?, ?, ?, ?, ?) "+
		"ON CONFLICT (platform, number) DO UPDATE SET name = excluded.name, key = excluded.key RETURNING id",
		platform, number, name, key, millis(now)).Scan(&id)
	return id, isNew, err
}

// Place gives the platform of a repository, its number there and its name. ErrUnknown: somebody else has the name now.
func (s *Store) Place(ctx context.Context, repository int64) (platform string, number int64, name string, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT platform, number, name FROM repositories WHERE id = ? AND key IS NOT NULL", repository).
		Scan(&platform, &number, &name)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrUnknown
	}
	return platform, number, name, err
}

// Repository that has this name on the platform now.
func (s *Store) Repository(ctx context.Context, platform, name string) (id int64, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT id FROM repositories WHERE platform = ? AND key = ?", platform, strings.ToLower(name)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrUnknown
	}
	return id, err
}

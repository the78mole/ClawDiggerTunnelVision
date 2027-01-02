package store

// @relation(REV-022, scope=file)

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Sign says that a part of the service has just worked.
func (s *Store) Sign(ctx context.Context, name string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO signs (name, at) VALUES (?, ?) ON CONFLICT DO UPDATE SET at = excluded.at", name, millis(now))
	return err
}

// LastSign of a part, zero: there was none.
func (s *Store) LastSign(ctx context.Context, name string) (at time.Time, err error) {
	var found int64
	err = s.db.QueryRowContext(ctx, "SELECT at FROM signs WHERE name = ?", name).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	return time.UnixMilli(found), err
}

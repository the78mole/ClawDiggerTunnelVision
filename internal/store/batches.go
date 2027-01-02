package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Batch whose cost is not known yet.
type Batch struct {
	ID    string
	Job   int64
	Model string
}

// Place of an answer in a job.
type Place struct{ Part, Step int }

// Ordered keeps a batch that the API has accepted, together with the data that find it again. Until its cost is known,
// what it costs at most counts for the limits. If the worker has lost its job, the batch is taken back.
func (s *Store) Ordered(ctx context.Context, lease Lease, batch Batch, most Money, at Place, data []byte) error {
	lost := false
	err := s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		err := keepAnswer(ctx, tx, lease, at, data)
		lost = errors.Is(err, ErrLeaseLost)
		if err != nil && !lost {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO batches (batch, job, model, payer, most, taken_back) SELECT ?, id, ?, payer, ?, ? FROM jobs WHERE id = ?",
			batch.ID, batch.Model, most, lost, batch.Job); err != nil {
			return err
		}
		return endRequest(ctx, tx, lease)
	})
	if err == nil && lost {
		return ErrLeaseLost
	}
	return err
}

// Paid records what an answer has cost and keeps it, both or nothing. batch is empty if it came without one. The cost also
// counts if the worker has lost its job, and that of a batch counts once, however often it is read.
func (s *Store) Paid(ctx context.Context, lease Lease, batch string, by Used, cost Money, at Place, data []byte, now time.Time) error {
	if cost < 0 {
		return errNegative
	}
	lost := false
	err := s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if err := settle(ctx, tx, lease.Job, batch, by, cost, now); err != nil {
			return err
		}
		if err := endRequest(ctx, tx, lease); err != nil {
			return err
		}
		err := keepAnswer(ctx, tx, lease, at, data)
		lost = errors.Is(err, ErrLeaseLost)
		if lost {
			return nil
		}
		return err
	})
	if err == nil && lost {
		return ErrLeaseLost
	}
	return err
}

// settle records a cost. A batch is forgotten with it, so a second time has no effect.
func settle(ctx context.Context, tx *sql.Tx, job int64, batch string, by Used, cost Money, now time.Time) error {
	var payer sql.NullString
	if batch != "" {
		err := tx.QueryRowContext(ctx, "DELETE FROM batches WHERE batch = ? RETURNING payer", batch).Scan(&payer)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
	}
	return spend(ctx, tx, job, payer, by, cost, now)
}

// TakeBack lets a job ask again without its batch. Settle counts what the batch costs all the same.
func (s *Store) TakeBack(ctx context.Context, lease Lease, batch string, at Place) error {
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE batches SET taken_back = 1 WHERE batch = ?", batch); err != nil {
			return err
		}
		return keepAnswer(ctx, tx, lease, at, []byte("{}"))
	})
}

// Abandoned gives the batches for whose answer nobody waits: they were taken back, or their job has ended.
func (s *Store) Abandoned(ctx context.Context) (found []Batch, err error) {
	rows, err := s.db.QueryContext(ctx, "SELECT batch, job, batches.model FROM batches JOIN jobs ON jobs.id = job "+
		"WHERE taken_back OR state NOT IN ('waiting', 'running') ORDER BY batch")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var one Batch
		if err := rows.Scan(&one.ID, &one.Job, &one.Model); err != nil {
			return nil, err
		}
		found = append(found, one)
	}
	return found, rows.Err()
}

// Settle records what a batch has cost without an answer for its job.
func (s *Store) Settle(ctx context.Context, batch Batch, used Used, cost Money, now time.Time) error {
	if cost < 0 {
		return errNegative
	}
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		return settle(ctx, tx, batch.Job, batch.ID, used, cost, now)
	})
}

var errNegative = errors.New("the cost is negative")

func endRequest(ctx context.Context, tx *sql.Tx, lease Lease) error {
	_, err := tx.ExecContext(ctx, "DELETE FROM requests WHERE job = ? AND lease = ?", lease.Job, lease.number)
	return err
}

func keepAnswer(ctx context.Context, tx *sql.Tx, lease Lease, at Place, data []byte) error {
	result, err := tx.ExecContext(ctx, "INSERT INTO answers (job, part, step, data) SELECT id, ?1, ?2, ?3 FROM jobs "+
		"WHERE id = ?4 AND "+holds("?5")+" ON CONFLICT DO UPDATE SET data = excluded.data", at.Part, at.Step, data, lease.Job, lease.number)
	return changed(result, err, ErrLeaseLost)
}

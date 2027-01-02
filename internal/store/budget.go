package store

// @relation(REV-013, REV-902, scope=file)

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/money"
)

// Money in millionths of a dollar.
type Money = money.Money

// Dollar is one dollar.
const Dollar = money.Dollar

// Limit for one window. Nothing may exceed a hard one. A soft one only holds up new reviews.
type Limit struct {
	Amount Money
	Hard   bool
}

// Limits for the cost of reviews.
type Limits struct {
	FiveHours, Week, Month Limit
	MonthStartsOn          int // day of the month from 1 to 28, in UTC
	Also                   []Budget
}

// LimitsOf the settings, as the database needs them.
func LimitsOf(from config.Limits) (Limits, error) {
	to := Limits{FiveHours: Limit{Amount: from.FiveHours}, Week: Limit{Amount: from.Week},
		Month: Limit{Amount: from.Month}, MonthStartsOn: from.MonthStartsOn}
	for _, name := range from.Hard {
		switch name {
		case "five_hours":
			to.FiveHours.Hard = true
		case "week":
			to.Week.Hard = true
		case "month":
			to.Month.Hard = true
		default: // a limit that was meant to be hard must never become a soft one
			return Limits{}, fmt.Errorf("unknown hard limit %q", name)
		}
	}
	return to, nil
}

// Budget per month that holds besides the limits of the server, for the jobs of one repository or of one payer. Other
// jobs are not affected, so callers can always give all budgets.
type Budget struct {
	Name string // for people
	Limit
	MonthStartsOn int
	Repository    int64  // 0: of all
	Payer         string // empty: of all
}

// Window of a limit.
type Window struct {
	Name string
	Limit
	Used   Money
	Resets time.Time // zero: nothing was spent, it has not begun
	scope  Budget    // whose cost counts
}

// Verdict about more cost. Without Start, Ready says when it may be possible, and is zero if it never is.
type Verdict struct {
	Start  bool
	Ready  time.Time
	Reason string
	Hard   bool   // no command helps
	Window string // name of the one that has no room
	Held   bool   // it has room, but others have reserved that, and may not need it
}

// The windows that begin with a request, by their names in the database.
var rolling = []struct {
	name   string
	length time.Duration
	limit  func(Limits) Limit
}{
	{"5 hours", 5 * time.Hour, func(l Limits) Limit { return l.FiveHours }},
	{"week", 7 * 24 * time.Hour, func(l Limits) Limit { return l.Week }},
}

// RequestLife is how long a request without an answer still counts. A worker has to give up its requests before that.
const RequestLife = 15 * time.Minute

// Poll is how long to wait if only the reviews of others hold up a job, since nobody knows what they will really cost.
const Poll = 10 * time.Minute

// querier is a transaction or the database.
type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Windows as they are now.
func (s *Store) Windows(ctx context.Context, limits Limits, now time.Time) ([]Window, error) {
	return windows(ctx, s.db, limits, now)
}

func windows(ctx context.Context, db querier, limits Limits, now time.Time) ([]Window, error) {
	found := []Window{}
	for _, one := range rolling {
		window := Window{Name: one.name, Limit: one.limit(limits)}
		var began int64
		var used Money
		err := db.QueryRowContext(ctx, "SELECT began, used FROM windows WHERE name = ?", window.Name).Scan(&began, &used)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if end := time.UnixMilli(began).Add(one.length); err == nil && now.Before(end) {
			window.Used, window.Resets = used, end
		}
		found = append(found, window)
	}
	for _, one := range append([]Budget{{Name: "month", Limit: limits.Month, MonthStartsOn: limits.MonthStartsOn}}, limits.Also...) {
		begin := monthBegan(one.MonthStartsOn, now)
		window := Window{Name: one.Name, Limit: one.Limit, Resets: begin.AddDate(0, 1, 0), scope: one}
		query := "SELECT COALESCE(SUM(cost), 0) FROM spending WHERE at >= ?1"
		if one.Repository != 0 || one.Payer != "" {
			query = "SELECT COALESCE(SUM(cost), 0) FROM spending JOIN jobs ON jobs.id = job WHERE at >= ?1 AND (?2 = 0 OR repository = ?2) " +
				"AND (?3 = '' OR spending.payer = ?3)"
		}
		if err := db.QueryRowContext(ctx, query, millis(begin), one.Repository, one.Payer).Scan(&window.Used); err != nil {
			return nil, err
		}
		found = append(found, window)
	}
	return found, nil
}

func (b Budget) covers(order Order) bool {
	return (b.Repository == 0 || b.Repository == order.Repository) && (b.Payer == "" || b.Payer == order.Payer)
}

// windowsFor are those that hold for a job.
func windowsFor(ctx context.Context, db querier, limits Limits, order Order, now time.Time) ([]Window, error) {
	all := limits.Also
	limits.Also = nil
	for _, budget := range all {
		if budget.covers(order) {
			limits.Also = append(limits.Also, budget)
		}
	}
	return windows(ctx, db, limits, now)
}

// inScope chooses the jobs that a budget is for, with the repository as the second value and the payer as the third one.
const inScope = "(?2 = 0 OR repository = ?2) AND (?3 = '' OR payer = ?3)"

// restOfJob is what a job will probably still cost. One that somebody has asked for does not wait for batches any more. From
// then on it costs the whole price, and nobody knows which part of it is done. So this is rather too much than too little.
const restOfJob = "MAX(0, estimate * IIF(batched > 0 AND requested, 2, 1) - (SELECT COALESCE(SUM(cost), 0) FROM spending WHERE job = jobs.id))"

// othersRest is what all begun jobs in a scope will probably still cost. A payer has had to be able to pay for all parts of a
// whole repository at its start. So later jobs must not use up its budget for those that have not begun. ?1 is the job that asks.
const othersRest = "SELECT COALESCE(SUM(" + restOfJob + " + IIF(?3 <> '' AND queued < (SELECT queued FROM jobs WHERE id = ?1), " +
	"(SELECT COALESCE(SUM(parts.estimate), 0) FROM parts WHERE job = jobs.id AND parts.state = 'open'), 0)), 0) " +
	"FROM jobs WHERE state IN ('waiting', 'running') AND " + inScope

// checked fits needed into the windows. For each of them, others gives a query for what is reserved by others within its
// scope, with job as the first value.
func checked(ctx context.Context, db querier, state []Window, needed Money, job int64, others string, beyond bool, now time.Time,
	more ...any) (Verdict, error) {
	held := make([]Money, len(state))
	for i, window := range state {
		if others == "" {
			break
		}
		values := append([]any{job, window.scope.Repository, window.scope.Payer}, more...)
		if err := db.QueryRowContext(ctx, others, values...).Scan(&held[i]); err != nil {
			return Verdict{}, err
		}
	}
	return decide(state, needed, held, beyond, now), nil
}

func monthBegan(day int, now time.Time) time.Time {
	now = now.UTC()
	begin := time.Date(now.Year(), now.Month(), day, 0, 0, 0, 0, time.UTC)
	if begin.After(now) {
		begin = begin.AddDate(0, -1, 0)
	}
	return begin
}

// Begin reserves the estimate of a review, if it fits into the limits together with what the other reviews that have
// begun will probably still cost. A review that somebody forces only meets hard limits. The same holds for one that has
// begun already, and it does not wait for the others: otherwise two that have paused could hold up each other. Request
// still keeps all of them within the hard limits.
func (s *Store) Begin(ctx context.Context, lease Lease, estimate Money, limits Limits, now time.Time) (Verdict, error) {
	if estimate < 0 {
		return Verdict{}, errors.New("the estimate is negative")
	}
	var verdict Verdict
	err := s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var force, hasBegun bool
		var paid Money
		var order Order
		err := tx.QueryRowContext(ctx, "SELECT repository, payer, force, "+begun+", (SELECT COALESCE(SUM(cost), 0) FROM spending WHERE job = jobs.id) "+
			"FROM jobs WHERE id = ? AND lease = ? AND state = 'running'", lease.Job, lease.number).Scan(&order.Repository, &order.Payer, &force, &hasBegun, &paid)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrLeaseLost
		} else if err != nil {
			return err
		}
		state, err := windowsFor(ctx, tx, limits, order, now)
		if err != nil {
			return err
		}
		needed, others := estimate, othersRest+" AND id <> ?1"
		if hasBegun {
			needed, others = max(0, estimate-paid), ""
		}
		verdict, err = checked(ctx, tx, state, needed, lease.Job, others, hasBegun || force, now)
		if err != nil || !verdict.Start {
			return err
		}
		// At least 1, because 0 means that nothing is reserved.
		_, err = tx.ExecContext(ctx, "UPDATE jobs SET estimate = ? WHERE id = ?", max(1, estimate), lease.Job)
		return err
	})
	return verdict, err
}

// Request reserves what one request to the model costs at most, if all hard limits have room for it. Spend ends the
// reservation. So workers that ask at the same time cannot exceed a hard limit together.
func (s *Store) Request(ctx context.Context, lease Lease, most Money, limits Limits, now time.Time) (Verdict, error) {
	if most <= 0 {
		return Verdict{}, errors.New("a request costs something")
	}
	var verdict Verdict
	err := s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var order Order
		err := tx.QueryRowContext(ctx, "SELECT repository, payer FROM jobs WHERE id = ?1 AND "+holds("?2"), lease.Job, lease.number).Scan(&order.Repository, &order.Payer)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrLeaseLost
		} else if err != nil {
			return err
		}
		state, err := windowsFor(ctx, tx, limits, order, now)
		if err != nil {
			return err
		}
		verdict, err = checked(ctx, tx, state, most, lease.Job, "SELECT COALESCE(SUM(most), 0) FROM (SELECT job, most FROM requests "+
			"WHERE NOT (job = ?1 AND lease = ?4) AND at > ?5 UNION ALL SELECT job, most FROM batches) JOIN jobs ON jobs.id = job WHERE "+inScope, true, now,
			lease.number, millis(now.Add(-RequestLife)))
		if err != nil || !verdict.Start {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM requests WHERE at <= ?", millis(now.Add(-RequestLife))); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO requests (job, lease, at, most) VALUES (?, ?, ?, ?) "+
			"ON CONFLICT DO UPDATE SET at = excluded.at, most = excluded.most", lease.Job, lease.number, millis(now), most)
		return err
	})
	return verdict, err
}

// decide whether needed fits next to what others have reserved but not spent, in every window. beyond: soft limits do not
// count.
func decide(state []Window, needed Money, others []Money, beyond bool, now time.Time) Verdict {
	verdict := Verdict{Start: true}
	for i, window := range state {
		if beyond && !window.Hard || needed == 0 {
			continue
		}
		left := window.Amount - window.Used
		switch {
		case needed > window.Amount:
			return Verdict{Hard: window.Hard, Window: window.Name, Reason: fmt.Sprintf("%s are needed, and the whole limit is %s (%s)", needed, window.Amount, window.Name)}
		case needed > left:
			if verdict.Start || window.Resets.After(verdict.Ready) {
				verdict.Ready, verdict.Window, verdict.Held = window.Resets, window.Name, false
				verdict.Reason = fmt.Sprintf("%s are needed, and %s are left (%s)", needed, max(0, left), window.Name)
			}
		case needed > left-others[i]:
			if ready := now.Add(Poll); verdict.Start || ready.After(verdict.Ready) {
				verdict.Ready, verdict.Window, verdict.Held = ready, window.Name, true
				verdict.Reason = fmt.Sprintf("other reviews may need the rest of a limit (%s)", window.Name)
			}
		default:
			continue
		}
		verdict.Start = false
		verdict.Hard = verdict.Hard || window.Hard
	}
	return verdict
}

// Used is what a request has used, for people.
type Used struct {
	Model         string
	Input, Output int64 // tokens, those from the cache count as well
}

// Spend records what a request has cost, 0 if it has failed. It also counts if the worker has lost its job, because it is paid anyway.
func (s *Store) Spend(ctx context.Context, lease Lease, by Used, cost Money, now time.Time) error {
	if cost < 0 {
		return errNegative
	}
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if err := spend(ctx, tx, lease.Job, sql.NullString{}, by, cost, now); err != nil {
			return err
		}
		return endRequest(ctx, tx, lease)
	})
}

// spend records a cost for a payer, or for the present one of the job.
func spend(ctx context.Context, tx *sql.Tx, job int64, payer sql.NullString, by Used, cost Money, now time.Time) error {
	if _, err := tx.ExecContext(ctx, "INSERT INTO spending (at, job, model, input, output, cost, payer) SELECT ?, id, ?, ?, ?, ?, COALESCE(?, payer) FROM jobs WHERE id = ?",
		millis(now), by.Model, by.Input, by.Output, cost, payer, job); err != nil {
		return err
	}
	for _, window := range rolling {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO windows (name, began, used) VALUES (?1, ?2, ?3) ON CONFLICT (name) DO UPDATE SET
    used = CASE WHEN ?2 >= began + ?4 THEN ?3 ELSE used + ?3 END,
    began = CASE WHEN ?2 >= began + ?4 THEN ?2 ELSE began END`,
			window.name, millis(now), cost, window.length.Milliseconds()); err != nil {
			return err
		}
	}
	return nil
}

// OverBudget means that the budget of a payer is not enough for the rest of a review that it would take over.
type OverBudget struct{ Needed, Left Money }

func (o *OverBudget) Error() string {
	return fmt.Sprintf("%s are needed, and %s are left", o.Needed, o.Left)
}

// Left of a budget in this month, without what the open jobs of its payer will probably still cost, besides one of them.
func (s *Store) Left(ctx context.Context, budget Budget, now time.Time, besides int64) (Money, error) {
	return left(ctx, s.db, budget, now, besides)
}

func left(ctx context.Context, db querier, budget Budget, now time.Time, besides int64) (Money, error) {
	state, err := windows(ctx, db, Limits{MonthStartsOn: 1, Also: []Budget{budget}}, now)
	if err != nil {
		return 0, err
	}
	var reserved Money // also for the parts of whole repositories that have not begun
	err = db.QueryRowContext(ctx, "SELECT COALESCE(SUM("+restOfJob+" + (SELECT COALESCE(SUM(parts.estimate), 0) FROM parts WHERE job = jobs.id AND parts.state = 'open')), 0) "+
		"FROM jobs WHERE payer = ? AND id <> ? AND state IN ('waiting', 'running')", budget.Payer, besides).Scan(&reserved)
	return budget.Amount - state[len(state)-1].Used - reserved, err
}

// Cost of a job so far.
func (s *Store) Cost(ctx context.Context, job int64) (cost Money, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT COALESCE(SUM(cost), 0) FROM spending WHERE job = ?", job).Scan(&cost)
	return cost, err
}

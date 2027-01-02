package desk

// @relation(REV-052, scope=file)

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/model"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/money"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/order"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/rights"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
)

// planned is how long before its start somebody can plan a review, and how long it may take then.
const planned = 24 * time.Hour

const busy Refusal = "A review of the whole repository waits or runs already."

const wholeTitle = "Whole repository"

// estimateWhole orders that the files are counted.
func (d *Desk) estimateWhole(ctx context.Context, about store.Known, deep bool) (string, int64, error) {
	if number, err := d.platform.Number(ctx, about.Name); err != nil {
		return "", 0, err
	} else if number != about.Number { // somebody else has taken over the name
		return "", 0, missing
	}
	head, err := d.platform.DefaultCommit(ctx, about.Name)
	if err != nil {
		return "", 0, err
	}
	job, err := d.store.Estimate(ctx, store.Order{Repository: about.ID, Head: head, Title: wholeTitle, Deep: deep}, d.now())
	if errors.Is(err, store.ErrBusy) {
		return "", 0, busy
	} else if err != nil {
		return "", 0, err
	}
	return "The files are counted now. Then this review has an estimate, and only starts when somebody orders that.", job, nil
}

// continueWhole offers the parts that the last review has left.
func (d *Desk) continueWhole(ctx context.Context, about store.Known) (string, int64, error) {
	prices := map[string]func(int) (money.Money, error){}
	job, err := d.store.ContinueWhole(ctx, about.ID, func(name string, lines int) (money.Money, error) {
		if prices[name] == nil {
			price, err := order.PartPrice(ctx, d.store, name)
			if err != nil {
				return 0, err
			}
			prices[name] = price
		}
		return prices[name](lines)
	}, d.now())
	switch {
	case errors.Is(err, store.ErrBusy):
		return "", 0, busy
	case errors.Is(err, store.ErrUnknown):
		return "", 0, Refusal("The last review of the whole repository has left nothing.")
	case err != nil:
		return "", 0, err
	}
	return "The rest of the review has an estimate, and only starts when somebody orders that.", job, nil
}

// startWhole confirms an estimate. A program always has to say how much it may cost.
//
// @relation(REV-073, REV-100, scope=function)
func (d *Desk) startWhole(ctx context.Context, from customer, about store.Known, offer store.Offered, what Order) (string, int64, error) {
	now := d.now()
	how := store.Start{Batch: what.Batch, Way: from.way}
	if offer.State != "offered" {
		return "", 0, Refusal("This review does not wait for a start.")
	}
	if !about.Paused.IsZero() {
		return "", 0, Refusal("The repository is paused.")
	}
	var err error
	if how.At, how.FinishBy, err = d.times(what); err != nil {
		return "", 0, err
	}
	dollars := offer.Estimate
	if what.Batch {
		dollars = model.InBatch(dollars)
	}
	if what.MaxDollars != "" || from.token != nil {
		most, err := money.Parse(what.MaxDollars.String())
		if err != nil {
			return "", 0, Refusal("max_dollars must say how much this may cost.")
		}
		if shown(dollars) > most {
			return "", 0, Refusal(fmt.Sprintf("The estimate of %s is above max_dollars.", shown(dollars)))
		}
	}
	if from.token != nil {
		own := rights.Budget(*from.token, d.settings.Limits.MonthStartsOn)
		how.Payer, how.Budget = from.token.ID, &own
	}
	err = d.store.StartWhole(ctx, what.Number, how, model.InBatch, now)
	var over *store.OverBudget
	switch {
	case errors.As(err, &over):
		return "", 0, Refusal(fmt.Sprintf("The review will cost about %s, and %s are left in the budget of the access token.", over.Needed, over.Left))
	case errors.Is(err, store.ErrUnknown):
		return "", 0, Refusal("This review does not wait for a start.")
	case err != nil:
		return "", 0, err
	}
	return fmt.Sprintf("The review is ordered and will probably cost %s.", shown(dollars)), what.Number, nil
}

// times at which a review starts and should be finished, zero: whenever it is ready.
//
// @relation(REV-074, REV-075, scope=function)
func (d *Desk) times(what Order) (start, finish time.Time, err error) {
	const wrong Refusal = "The times must lie within a day, and the end after the start."
	const far = 1 << 40 // seconds, so that no calculation with a time can overflow
	start = d.now()
	latest := start.Add(planned)
	if what.StartAt < 0 || what.StartAt > far || what.FinishBy < 0 || what.FinishBy > far {
		return start, finish, wrong
	}
	if at := time.Unix(what.StartAt, 0); at.After(start) {
		start = at
	}
	if start.After(latest) {
		return start, finish, wrong
	}
	if what.FinishBy == 0 {
		return start, finish, nil
	}
	if !what.Batch {
		return start, finish, Refusal("finish_by is only for the Batch API.")
	}
	finish = time.Unix(what.FinishBy, 0)
	if !finish.After(start) || finish.After(start.Add(planned)) {
		return start, finish, wrong
	}
	return start, finish, nil
}

// shown is an amount as people see it, so that nobody is refused for a fraction of a cent.
func shown(dollars money.Money) money.Money {
	const cent = money.Dollar / 100
	return max(cent, (dollars+cent/2)/cent*cent)
}

// @relation(REV-076, scope=function)
func (d *Desk) stopWhole(ctx context.Context, what Order) (string, int64, error) {
	err := d.store.StopWhole(ctx, what.Number, what.AtOnce, d.now())
	if errors.Is(err, store.ErrUnknown) {
		return "", 0, Refusal("This review has ended already.")
	}
	return "The review is stopped. What is finished stays.", what.Number, err
}

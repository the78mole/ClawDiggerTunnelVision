// Package order puts reviews into the queue that somebody has asked for, whether with a command, on the web page or with an
// access token.
package order

import (
	"context"
	"log/slog"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
)

// Platform says what the newest commit of a branch is.
type Platform interface {
	NewestCommit(ctx context.Context, name, branch string) (string, error)
}

// Queue takes reviews. Whether somebody may order one is decided before, for programs and the web page in the package desk.
type Queue struct {
	Platform Platform
	Store    *store.Store
	Now      func() time.Time
}

// GoesOn says whether an order is for the same review as the latest job of the pull request. Then it begins nothing new.
func GoesOn(latest *store.Seen, pull platform.Pull, deep bool) bool {
	return latest != nil && latest.Head == pull.Head && latest.Deep == deep
}

// Review that a person has asked for, also of a pull request that was already reviewed or merged. order has what they want.
// With a budget, its payer pays for the rest of a review that it takes over. Gives the job, and whether it is a new one: a review of the same commit that waits goes on at once instead.
//
// @relation(REV-009, REV-027, scope=function)
func (q Queue) Review(ctx context.Context, name string, id int64, pull platform.Pull, order store.Order, budget *store.Budget) (job int64, isNew bool, err error) {
	latest, err := q.Store.Latest(ctx, id, pull.Number)
	if err != nil {
		return 0, false, err
	}
	if GoesOn(latest, pull, order.Deep) {
		// It goes on with what it has found so far.
		if going, err := q.Store.Hurry(ctx, latest.ID, order, budget, q.Now()); going || err != nil {
			return latest.ID, false, err
		}
		if latest.State == "running" || latest.State == "waiting" && latest.Requested && (latest.Force || !order.Force) {
			return latest.ID, false, nil
		}
	}
	order.Requested, order.Ready = true, q.Now()
	return q.Add(ctx, name, id, pull, order)
}

// Add a job. The target branch goes on, and its state of now belongs to the review, also if the pull request is merged before
// a review starts that somebody asked for.
func (q Queue) Add(ctx context.Context, name string, id int64, pull platform.Pull, order store.Order) (job int64, isNew bool, err error) {
	order.Repository, order.Number, order.Head, order.Target = id, pull.Number, pull.Head, pull.Base
	order.Title, order.Body = pull.Title, pull.Body
	if pull.Open {
		if order.Target, err = q.Platform.NewestCommit(ctx, name, pull.BaseBranch); err != nil {
			return 0, false, err
		}
	}
	job, isNew, err = q.Store.Add(ctx, order, q.Now())
	if isNew && err == nil {
		slog.Info("a job was added", "repository", name, "number", pull.Number, "job", job, "skipped", order.Skip)
	}
	return job, isNew, err
}

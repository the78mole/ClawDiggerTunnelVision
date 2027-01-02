package worker

// @relation(REV-052, REV-120, scope=file)

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/engine"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/mirror"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/model"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/money"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/order"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/rights"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
)

const (
	// Parts of a whole repository that wait for their batches side by side.
	sideBySide = 8
	// What a part probably needs without batches. The first reviews of up to 3100 lines took 4 to 8 minutes.
	partTime = 10 * time.Minute
)

// whole does one step in the review of a whole repository. Then the job waits again, so pull requests come in between.
func (r *review) whole(ctx context.Context) error {
	w, job := r.worker, r.job
	_, number, name, err := w.Store.Place(ctx, job.Repository)
	if errors.Is(err, store.ErrUnknown) {
		return skipped("the name belongs to another repository now")
	} else if err != nil {
		return err
	}
	r.repository, r.label, r.kept = name, name+" (whole)", job.Kept
	state, err := w.Store.Whole(ctx, job.Job)
	if errors.Is(err, store.ErrUnknown) {
		return r.count(ctx, number)
	} else if err != nil {
		return err
	}
	r.batches = state.Batch
	limits, err := store.LimitsOf(w.Settings.Limits)
	if err != nil {
		return err
	}
	if err := r.choose(ctx, state, limits); err != nil {
		return err
	}
	if state, err = w.Store.Whole(ctx, job.Job); err != nil { // why it has ended can be new
		return err
	}
	if r.part == nil && !r.hasDone && state.Done < state.Total { // without parts of its own, only the result was missing
		if slices.Contains([]string{store.Stopped, store.Aborted, store.Inactive}, state.Ended) {
			return skipped(state.Ended)
		}
		return &notReviewed{state: "failed", reason: state.Ended}
	}
	repository, err := r.newest(ctx, number)
	if err != nil {
		return err
	}
	if r.part == nil {
		return r.combine(ctx, repository, state)
	}
	return r.review(ctx, repository)
}

// newest state of the repository when somebody ordered the review, with its settings.
func (r *review) newest(ctx context.Context, number int64) (*mirror.Repository, error) {
	w, job := r.worker, r.job
	if now, err := w.Platform.Number(ctx, r.repository); err != nil {
		return nil, err
	} else if now != number { // somebody else has the name
		return nil, errors.New("the platform has another repository under this name")
	}
	access, err := w.Platform.Access(ctx, r.repository)
	if err != nil {
		return nil, err
	}
	repository, err := w.Mirror.Fetch(ctx, job.Repository, access, job.Head)
	if err != nil {
		return nil, err
	}
	return repository, r.read(ctx, repository)
}

// stepOf is a task for the engine.
func (r *review) stepOf(step engine.Step) (engine.Job, error) {
	r.step = step
	settings, err := json.Marshal(r.settings)
	return engine.Job{Whole: step, Head: r.job.Head, Settings: settings, Earlier: json.RawMessage("[]"), Unread: []string{}, Marker: r.kept.Marker,
		CacheHour: r.batches}, err
}

// count what there is to review. It only costs money after somebody has seen the estimate.
func (r *review) count(ctx context.Context, number int64) error {
	w, job := r.worker, r.job
	repository, err := r.newest(ctx, number)
	if err != nil {
		return err
	}
	task, err := r.stepOf(engine.Split)
	if err != nil {
		return err
	}
	found, err := r.session(ctx, repository, task)
	if err != nil {
		return err
	}
	if len(found.Parts) == 0 {
		return skipped("there are only generated or ignored files and data")
	}
	name := r.settings.Model
	if job.Deep {
		name = w.Settings.DeepModel
	}
	price, err := order.PartPrice(ctx, w.Store, name)
	if err != nil {
		return err
	}
	parts := make([]store.Part, len(found.Parts))
	for i, one := range found.Parts {
		parts[i] = store.Part{Lines: one.Lines, Files: one.Files}
		if parts[i].Estimate, err = price(one.Lines); err != nil {
			return err
		}
	}
	slog.Info("a whole repository waits for a confirmation", "job", job.Job, "name", r.label, "parts", len(parts))
	return w.Store.Offer(ctx, job.Lease, name, parts, found.LeftOut)
}

// choose the part that can go on now, or begin the next one. Without a part and without an error, no one is left.
func (r *review) choose(ctx context.Context, state *store.Whole, limits store.Limits) error {
	w, job, now := r.worker, r.job, r.worker.Now()
	price, err := order.PartPrice(ctx, w.Store, r.kept.Model)
	if err != nil {
		return err
	}
	parts, err := w.Store.Parts(ctx, job.Job)
	if err != nil {
		return err
	}
	var begun, open []store.Part
	for _, one := range parts {
		switch one.State {
		case store.PartBegun:
			begun = append(begun, one)
		case store.PartOpen:
			open = append(open, one)
		case store.PartDone:
			r.hasDone = true
		}
	}
	// Asked again every time. If one part was faster than expected, the others can stay in their batches for longer.
	hurry := !state.FinishBy.IsZero() && !now.Add(time.Duration(len(begun)+len(open))*partTime).Before(state.FinishBy)
	next := time.Time{}
	later := func(ready time.Time) {
		if next.IsZero() || ready.Before(next) {
			next = ready
		}
	}
	// What has begun is finished, also if the repository is paused now.
	for _, one := range begun {
		if one.Ready.After(now) {
			later(one.Ready)
			continue
		}
		if ready, err := r.goOn(ctx, one, hurry, limits, price); err != nil || ready.IsZero() {
			return err
		} else {
			later(ready)
		}
	}
	most := 1
	if state.Batch {
		most = sideBySide
	}
	if len(open) > 0 && len(begun) < most {
		var decision *notReviewed
		var wait *engine.Pause
		err := r.begin(ctx, open[0], hurry, limits, price)
		switch {
		case len(begun) == 0 || err == nil && r.part != nil:
			return err
		case err == nil || errors.As(err, &wait): // those that have begun go on
		case errors.As(err, &decision):
			if err := w.Store.LeaveParts(ctx, job.Lease, decision.reason, 0); err != nil {
				return err
			}
		default:
			return err
		}
	}
	if len(begun) == 0 {
		return nil
	}
	reason := "the answers come in batches"
	if !state.Batch { // the part has failed
		reason = job.Reason
	}
	return &engine.Pause{Until: next, Reason: reason}
}

// goOn with a part that has begun. Gives a time if its batch still takes until then.
func (r *review) goOn(ctx context.Context, part store.Part, hurry bool, limits store.Limits, price func(int) (money.Money, error)) (ready time.Time, err error) {
	w, now := r.worker, r.worker.Now()
	if hurry { // the limits have only been checked for the price of batches. If the rest does not fit, it stays there
		whole, err := price(part.Lines)
		if err != nil {
			return time.Time{}, err
		}
		if hurry, err = r.reserve(ctx, part, whole, limits); err != nil {
			return time.Time{}, err
		}
	}
	r.part, r.payer = &part, r.payerOf(part, hurry, limits)
	var pause *engine.Pause
	if err := r.payer.Waits(ctx); errors.As(err, &pause) && !pause.API {
		r.part = nil
		return pause.Until, w.Store.LaterPart(ctx, r.job.Lease, part.Number, pause.Until, false)
	} else if err != nil {
		return now, err
	}
	return time.Time{}, nil
}

// reserve the full price of a part that has begun in batches. false: there is no room for it.
func (r *review) reserve(ctx context.Context, part store.Part, dollars money.Money, limits store.Limits) (bool, error) {
	var decision *notReviewed
	if err := r.ask(ctx); errors.As(err, &decision) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	verdict, err := r.worker.Store.BeginPart(ctx, r.job.Lease, part.Number, dollars, r.with(limits), r.worker.Now())
	return verdict.Start, err
}

// with the budget of the access token, if there is one.
func (r *review) with(limits store.Limits) store.Limits {
	if r.budget != nil {
		limits.Also = append(slices.Clone(limits.Also), *r.budget)
	}
	return limits
}

func (r *review) payerOf(part store.Part, hurry bool, limits store.Limits) *engine.Payer {
	w := r.worker
	return &engine.Payer{Store: w.Store, Claude: w.Claude, Lease: r.job.Lease, Part: store.AnswersOf(part.Number), Limits: limits, Model: r.kept.Model,
		Now: w.Now, Batch: r.batches, Hurry: hurry}
}

// begin the next part, if nothing holds it up. Otherwise it says why, or nothing if somebody has stopped the review just now.
func (r *review) begin(ctx context.Context, part store.Part, hurry bool, limits store.Limits, price func(int) (money.Money, error)) error {
	w, job, now := r.worker, r.job, r.worker.Now()
	if part.Ready.After(now) { // it has failed, and the others would probably fail as well
		return &engine.Pause{Until: part.Ready, Reason: job.Reason}
	}
	if active, err := w.repositories().IsActive(ctx, r.repository); err != nil {
		return err
	} else if !active {
		return skipped(store.Inactive)
	}
	if _, isPaused, err := w.repositories().PausedSince(ctx, r.repository); err != nil {
		return err
	} else if isPaused {
		return &engine.Pause{Until: now.Add(store.Poll), Reason: store.Paused}
	}
	if err := r.ask(ctx); err != nil {
		return err
	}
	dollars, err := price(part.Lines)
	if err != nil {
		return err
	}
	if r.batches && !hurry {
		dollars = model.InBatch(dollars)
	}
	verdict, err := w.Store.BeginPart(ctx, job.Lease, part.Number, dollars, r.with(limits), now)
	if errors.Is(err, store.ErrUnknown) {
		return nil
	} else if err != nil {
		return err
	}
	if !verdict.Start && (verdict.Ready.IsZero() || verdict.Window == rights.BudgetName && !verdict.Held) { // nobody waits for the next month
		return refused(verdict.Reason)
	}
	if !verdict.Start {
		return &engine.Pause{Until: verdict.Ready, Reason: verdict.Reason, Limit: true, Hard: verdict.Hard}
	}
	r.part, r.payer = &part, r.payerOf(part, hurry, limits)
	if r.kept.Marker == "" {
		r.kept.Marker = newMarker()
		if err := w.Store.Keep(ctx, job.Lease, r.kept); err != nil {
			return err
		}
	}
	slog.Info("a part starts", "job", job.Job, "name", r.label, "part", part.Number, "model", r.kept.Model, "batches", r.batches && !hurry, "lines", part.Lines,
		"estimate", dollars)
	return nil
}

// review the chosen part, or do its next step in batches.
func (r *review) review(ctx context.Context, repository *mirror.Repository) error {
	w, job := r.worker, r.job
	r.settings.Model = r.kept.Model
	task, err := r.stepOf(engine.Review)
	if err != nil {
		return err
	}
	task.Files = r.part.Files
	result, err := r.session(ctx, repository, task)
	if err != nil {
		return err
	}
	slog.Info("a part is finished", "job", job.Job, "name", r.label, "part", r.part.Number, "findings", result.Findings)
	if err := w.Store.KeepPart(ctx, job.Lease, r.part.Number, result.Review, r.payer.Price); err != nil {
		return err
	}
	return w.Store.Postpone(ctx, job.Lease, w.Now(), "")
}

// combine the results of all parts.
func (r *review) combine(ctx context.Context, repository *mirror.Repository, state *store.Whole) error {
	r.settings.Model = r.kept.Model
	task, err := r.stepOf(engine.Combine)
	if err != nil {
		return err
	}
	if task.Done, err = r.worker.Store.DoneParts(ctx, r.job.Job); err != nil {
		return err
	}
	leftOut := state.LeftOut
	if leftOut == nil {
		leftOut = []string{}
	}
	task.About = map[string]any{"parts": map[string]int{"done": state.Done, "total": state.Total}, "left_out": leftOut, "ended": state.Ended}
	result, err := r.session(ctx, repository, task)
	if err != nil {
		return err
	}
	return r.keep(ctx, result)
}

// endWhole writes down how a step went. stopped: the service ends, which is no failure.
func (r *review) endWhole(ctx context.Context, stopped bool, failed error) error {
	w, job, now := r.worker, r.job, r.worker.Now()
	log := slog.With("job", job.Job, "name", r.label)
	var decision *notReviewed
	var pause *engine.Pause
	switch {
	case failed == nil:
		return nil
	case errors.Is(failed, store.ErrLeaseLost):
		log.Info("another worker has the job, or somebody has stopped it at once")
		return nil
	case stopped:
		return r.later(ctx, now, now, false, job.Reason)
	case errors.As(failed, &decision):
		log.Info("no review", "state", decision.state, "reason", decision.reason)
		return r.giveUp(ctx, decision.state, decision.reason)
	case errors.As(failed, &pause) && !pause.API:
		log.Info("waits", "reason", pause.Reason, "until", pause.Until)
		reason := pause.Reason
		if pause.Limit {
			reason = store.LimitMark + reason
		}
		if r.part == nil {
			return w.Store.Postpone(ctx, job.Lease, pause.Until, reason)
		}
		if pause.Until.IsZero() { // in the middle of a part, only a hard limit can do this
			return r.leave(ctx, reason)
		}
		return r.later(ctx, pause.Until, now, false, reason) // other parts can perhaps go on
	}
	attempts := job.Attempts
	if r.part != nil {
		attempts = r.part.Attempts
	}
	log.Error("the review failed", "error", failed, "attempt", attempts+1)
	if attempts < len(retries) {
		ready := now.Add(retries[attempts])
		if r.part != nil {
			return r.later(ctx, ready, now, true, failed.Error())
		}
		return w.Store.Retry(ctx, job.Lease, ready, failed.Error())
	}
	if r.part != nil {
		return r.leave(ctx, failed.Error())
	}
	return r.giveUp(ctx, "failed", failed.Error())
}

// later goes on with the part at one time, and with the job at another one.
func (r *review) later(ctx context.Context, part, all time.Time, failed bool, reason string) error {
	w, job := r.worker, r.job
	if r.part != nil {
		if err := w.Store.LaterPart(ctx, job.Lease, r.part.Number, part, failed); err != nil {
			return err
		}
	}
	return w.Store.Postpone(ctx, job.Lease, all, reason)
}

// leave the part that has failed for good. The others that have begun go on, and no other one begins.
//
// @relation(REV-127, scope=function)
func (r *review) leave(ctx context.Context, reason string) error {
	w, job := r.worker, r.job
	if err := w.Store.LeaveParts(ctx, job.Lease, reason, r.part.Number); err != nil {
		return err
	}
	return w.Store.Postpone(ctx, job.Lease, w.Now(), reason)
}

// giveUp ends the job. If parts are finished and others are not, those become the result first.
func (r *review) giveUp(ctx context.Context, state, reason string) error {
	w, job := r.worker, r.job
	parts, err := w.Store.Parts(ctx, job.Job)
	if err != nil {
		return err
	}
	isUnfinished := func(one store.Part) bool { return one.State == store.PartOpen || one.State == store.PartBegun }
	isDone := func(one store.Part) bool { return one.State == store.PartDone }
	if !slices.ContainsFunc(parts, isUnfinished) || !slices.ContainsFunc(parts, isDone) {
		return w.Store.Finish(ctx, job.Lease, state, reason)
	}
	if err := w.Store.LeaveAllParts(ctx, job.Lease, reason); err != nil {
		return err
	}
	return w.Store.Postpone(ctx, job.Lease, w.Now(), reason)
}

package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/engine"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/run"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/texts"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/translate"
)

// Parts of a job whose answers are kept apart from those of the review.
const (
	forGuide = 1
	forTexts = 2 // those of the parts of a whole repository come after them
)

// guideTime is the longest that a guide takes, and then somebody else can have the order.
const guideTime = 20 * time.Minute

// small is a payer for the small model, which writes the guide and translates. Without it, the review is still complete.
func (w *Worker) small(lease store.Lease, limits store.Limits, part int) *engine.Payer {
	return &engine.Payer{Store: w.Store, Claude: w.Claude, Lease: lease, Part: part, Limits: limits, Model: w.Settings.GuideModel, Now: w.Now}
}

// optional makes a refusal from what would hold up something that is needed: a limit, or a problem of the API.
func optional(answer *engine.Answer, err error) (*engine.Answer, error) {
	var pause *engine.Pause
	if errors.As(err, &pause) {
		return nil, engine.Refused(pause.Reason)
	}
	return answer, err
}

// Guide asks the small model for the reviewer's guide.
//
// @relation(REV-006, scope=function)
func (r *review) Guide(ctx context.Context, request *engine.Request) (*engine.Answer, error) {
	return optional(r.small.Message(ctx, request))
}

// texts in the language of the repository. Those that nobody has translated yet stay English if that does not work now.
//
// @relation(REV-047, scope=function)
func (r *review) texts(ctx context.Context) (map[string]string, error) {
	w, language := r.worker, r.settings.Language
	known, err := w.Store.Texts(ctx, language)
	if err != nil {
		return nil, err
	}
	missing := texts.New(language, known).Missing(language)
	if len(missing) == 0 {
		return known, nil
	}
	payer := w.small(r.job.Lease, r.payer.Limits, forTexts)
	send := func(ctx context.Context, request *engine.Request) (*engine.Answer, error) {
		return optional(payer.Message(ctx, request))
	}
	translated, err := translate.Texts(ctx, engine.Policy{Model: w.Settings.GuideModel, Effort: "medium", Small: true}, send, language, missing)
	if errors.Is(err, store.ErrLeaseLost) || ctx.Err() != nil {
		return nil, err
	}
	if err != nil {
		slog.Warn("the fixed texts stay English for now", "language", language, "error", err)
		return known, nil
	}
	if err := w.Store.KeepTexts(ctx, language, translated); err != nil {
		return nil, err
	}
	maps.Copy(translated, known)
	return translated, nil
}

// describe writes the guide for a finished review that waits for a new one. Gives false if none does.
func (w *Worker) describe(ctx context.Context, socket string) (bool, error) {
	order, err := w.Store.ClaimGuide(ctx, w.Now(), guideTime)
	if order == nil || err != nil {
		return false, err
	}
	within, cancel := context.WithTimeout(ctx, guideTime-time.Minute)
	defer cancel()
	r := &review{worker: w, job: &order.Job, socket: socket, label: fmt.Sprintf("repository %d", order.Repository)}
	guide := ""
	failed := run.Safely("worker", func() (err error) {
		guide, err = r.guideAlone(within, order.Base)
		return err
	}, "job", order.Job.Job)
	last, done := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer done()
	switch {
	case failed == nil:
		slog.Info("the guide is written again", "job", order.Job.Job, "name", r.label)
		return true, w.Store.FinishGuide(last, order.Lease, guide)
	case errors.Is(failed, store.ErrLeaseLost):
		return true, nil
	case ctx.Err() != nil: // the service ends, which is no failure
		return true, w.Store.RetryGuide(last, order.Lease, w.Now(), false)
	case errors.Is(failed, errDown): // neither is that, and another worker can write it
		return true, w.Store.RetryGuide(last, order.Lease, w.Now().Add(idle), false)
	}
	slog.Error("no new guide", "job", order.Job.Job, "name", r.label, "error", failed)
	if order.Attempts >= len(retries) {
		return true, w.Store.FinishGuide(last, order.Lease, "")
	}
	return true, w.Store.RetryGuide(last, order.Lease, w.Now().Add(retries[order.Attempts]), true)
}

// guideAlone lets the engine write only the guide. Gives it as JSON, or an empty text if the model gave no answer. Then an
// earlier one stays.
func (r *review) guideAlone(ctx context.Context, base string) (string, error) {
	w, job := r.worker, r.job
	_, _, name, err := w.Store.Place(ctx, job.Repository)
	if errors.Is(err, store.ErrUnknown) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	r.repository, r.label = name, fmt.Sprintf("%s#%d", name, job.Number)
	if publishes, err := w.repositories().Publishes(ctx, name); !publishes || err != nil {
		return "", err
	}
	access, err := w.Platform.Access(ctx, name)
	if err != nil {
		return "", err
	}
	repository, err := w.Mirror.Fetch(ctx, job.Repository, access, job.Target, job.Head)
	if err != nil {
		return "", err
	}
	var decision *notReviewed
	if err := r.read(ctx, repository); errors.As(err, &decision) { // the settings are broken or switch the service off
		return "", nil
	} else if err != nil {
		return "", err
	}
	limits, err := store.LimitsOf(w.Settings.Limits)
	if err != nil {
		return "", err
	}
	r.small = w.small(job.Lease, limits, forGuide)
	settings, err := json.Marshal(r.settings)
	if err != nil {
		return "", err
	}
	pack, size, err := repository.Pack(ctx, base, job.Head, "")
	if err != nil {
		return "", err
	}
	defer pack.Close()
	connection, err := w.dial(ctx, r.socket)
	if err != nil {
		return "", err
	}
	// With a new marker, the answer is a new one, too.
	result, err := engine.Run(ctx, connection, engine.Job{Base: base, Head: job.Head, Settings: settings, Earlier: json.RawMessage("[]"), Unread: []string{},
		Description: describedBy(job), Marker: newMarker(), Guide: w.Settings.GuideModel, OnlyGuide: true, Pack: size}, pack, engine.Policy{}, r)
	if err != nil || string(result.Guide) == "null" {
		return "", err
	}
	return string(result.Guide), nil
}

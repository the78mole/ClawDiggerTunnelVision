package worker

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/engine"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/mirror"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/model"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/money"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/publish"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/rights"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
)

// Reasons of jobs that wait or end without a review.
const (
	conflict = store.Conflict
)

const (
	// Between two looks whether a merge conflict is gone. A push ends the wait at once.
	conflictPoll = 5 * time.Minute
	// Until the platform is asked again if it does not know yet whether there is one, and until that does not matter.
	conflictUnknown, conflictPatience = 15 * time.Second, 2 * time.Minute
	// Until a review with batches goes on without them.
	batchPatience = 24 * time.Hour
)

// review is the work on one job. It is also the host of the engine.
type review struct {
	worker     *Worker
	job        *store.Job
	socket     string
	label      string // for the log
	repository string // its name, once it is known
	language   string

	pull     *platform.Pull // nil: the review has begun, or a person wants it all the same
	settings config.Review
	kept     store.Kept
	begun    bool
	base     string
	earlier  *store.Earlier
	plan     engine.Plan
	payer    *engine.Payer
	small    *engine.Payer // for the guide
	budget   *store.Budget // of the access token that has ordered it

	// Only for whole repositories.
	step    engine.Step
	part    *store.Part // that is reviewed now
	batches bool        // several parts wait side by side
	hasDone bool        // whether parts of this job are finished
}

func (r *review) run(ctx context.Context) error {
	w, job := r.worker, r.job
	if job.Number == 0 {
		return r.whole(ctx)
	}
	r.begun = job.Begun && job.Model != ""
	_, number, name, err := w.Store.Place(ctx, job.Repository)
	if errors.Is(err, store.ErrUnknown) {
		return skipped("the name belongs to another repository now")
	} else if err != nil {
		return err
	}
	r.repository, r.label = name, fmt.Sprintf("%s#%d", name, job.Number)
	if !r.begun {
		if err := r.look(ctx, number); err != nil {
			return err
		}
		if err := r.ask(ctx); err != nil {
			return err
		}
	}
	access, err := w.Platform.Access(ctx, name)
	if err != nil {
		return err
	}
	repository, err := w.Mirror.Fetch(ctx, job.Repository, access, job.Target, job.Head)
	if err != nil {
		return err
	}
	if err := r.read(ctx, repository); err != nil {
		return err
	}
	if err := r.decide(); err != nil {
		return err
	}
	if r.begun {
		if err := r.payer.Waits(ctx); err != nil {
			return err
		}
	}
	task, err := r.task(ctx, repository)
	if err != nil {
		return err
	}
	return r.lead(ctx, repository, task)
}

// look asks the platform again, because the job can have waited for a long time. What has begun is finished in any case.
func (r *review) look(ctx context.Context, number int64) error {
	w, job := r.worker, r.job
	if active, err := w.repositories().IsActive(ctx, r.repository); err != nil {
		return err
	} else if !active {
		return skipped(store.Inactive)
	}
	if _, isPaused, err := w.repositories().PausedSince(ctx, r.repository); err != nil {
		return err
	} else if isPaused {
		return skipped(store.Paused)
	}
	pull, err := w.Platform.Pull(ctx, r.repository, job.Number)
	if err != nil {
		return err
	}
	if pull.RepositoryNumber != number { // somebody else has the name, and must not get a review of the earlier code
		return errors.New("the platform has another repository under this name")
	}
	if job.Requested {
		return nil
	}
	switch {
	case !pull.Open:
		return skipped(store.Closed)
	case pull.Head != job.Head:
		return skipped(store.Moved)
	case pull.Draft:
		return skipped(store.Draft)
	}
	r.pull = &pull
	target, err := w.Platform.NewestCommit(ctx, r.repository, pull.BaseBranch) // it can have gone on, or be another one now
	if err != nil {
		return err
	}
	job.Target, job.Title, job.Body = target, pull.Title, pull.Body
	return w.Store.Renew(ctx, job.Lease, target, pull.Title, pull.Body)
}

// ask once more whether the access token that has ordered this may still do that. Its budget only counts until the review
// begins. What has begun is finished, as for the limits.
//
// @relation(REV-099, REV-100, scope=function)
func (r *review) ask(ctx context.Context) error {
	w, job := r.worker, r.job
	if job.Payer == "" {
		return nil
	}
	token, err := rights.NewTokens(w.Settings, w.Store, w.Now).ByID(ctx, job.Payer)
	if errors.Is(err, rights.ErrNoToken) {
		return refused("the access token that asked for it does not hold any more")
	} else if err != nil {
		return err
	}
	if !rights.MaySee(token, job.Repository) || rights.Level(token, job.Way) != rights.Write {
		return refused("the access token that asked for it may not do that any more")
	}
	budget := rights.Budget(token, w.Settings.Limits.MonthStartsOn)
	r.budget = &budget
	return nil
}

// read gets the settings and rules from the target branch, so that a change cannot decide about its own review.
//
// @relation(REV-018, REV-105, REV-112, scope=function)
func (r *review) read(ctx context.Context, repository *mirror.Repository) error {
	file, text, found, overruled := config.Files[0], "", false, ""
	for _, path := range config.Files {
		content, exists, err := repository.File(ctx, r.job.Target, path)
		if err != nil {
			return err
		}
		if exists && found {
			overruled = path
		} else if exists {
			file, text, found = path, content, true
		}
	}
	var broken error
	settings, err := r.worker.Settings.ForRepository(file, text)
	if err == nil {
		r.language = settings.Language
		if !settings.Enabled {
			return skipped("switched off in " + file)
		}
		settings, err = settings.WithOwnRules(func(path string) (string, bool, error) {
			content, exists, err := repository.File(ctx, r.job.Target, path)
			if err != nil {
				broken = err
			}
			return content, exists, err
		})
	}
	if broken != nil {
		return broken
	}
	if err != nil {
		return refused(err.Error())
	}
	settings.Overruled = overruled
	r.settings = settings
	return nil
}

// decide what stays the same until the end of the review.
//
// @relation(REV-037, REV-038, REV-115, scope=function)
func (r *review) decide() error {
	w, job := r.worker, r.job
	if r.begun {
		r.kept = job.Kept
	} else {
		r.kept = store.Kept{Model: r.settings.Model, Marker: newMarker()}
		if job.Deep {
			r.kept.Model = w.Settings.DeepModel
		}
		if !job.Requested && slices.Contains(r.settings.Batch, job.Group) {
			r.kept.Batched = w.Now()
		}
	}
	r.settings.Model = r.kept.Model
	limits, err := store.LimitsOf(w.Settings.Limits)
	r.payer = &engine.Payer{
		Store: w.Store, Claude: w.Claude, Lease: job.Lease, Limits: limits, Model: r.kept.Model, Now: w.Now, Batch: r.batched(),
		Hurry: job.Requested || r.batched() && w.Now().Sub(r.kept.Batched) > batchPatience,
	}
	r.small = w.small(job.Lease, limits, forGuide)
	return err
}

// newMarker separates text of strangers in the requests.
func newMarker() string {
	marker := make([]byte, 8)
	_, _ = rand.Read(marker) // never fails, see its documentation
	return hex.EncodeToString(marker)
}

// describedBy is what the author says about the change.
func describedBy(job *store.Job) string { return job.Title + "\n\n" + job.Body }

func (r *review) batched() bool { return !r.kept.Batched.IsZero() }

// task says to the engine what to review.
func (r *review) task(ctx context.Context, repository *mirror.Repository) (engine.Job, error) {
	w, job := r.worker, r.job
	base, err := repository.MergeBase(ctx, job.Target, job.Head)
	if err != nil {
		return engine.Job{}, err
	}
	r.base = base
	settings, err := json.Marshal(r.settings)
	if err != nil {
		return engine.Job{}, err
	}
	task := engine.Job{Base: base, Head: job.Head, Settings: settings, Earlier: json.RawMessage("[]"), Unread: []string{},
		Description: describedBy(job), Marker: r.kept.Marker, CacheHour: r.batched()}
	if publishes, err := w.repositories().Publishes(ctx, r.repository); err != nil {
		return engine.Job{}, err
	} else if publishes {
		task.Guide = w.Settings.GuideModel
	}
	if r.earlier, err = w.Store.Before(ctx, job); err != nil || r.earlier == nil {
		return task, err
	}
	if r.earlier.Unread != nil {
		task.Unread = r.earlier.Unread
	}
	head, before, findings, err := openFindings(r.earlier)
	if err != nil {
		return engine.Job{}, err
	}
	task.Earlier, task.LookAgain = findings, head != job.Head
	since, err := r.since(ctx, repository, head, before)
	task.Since = since
	return task, err
}

// since gives the commit of the last review if only what is new since then has to be read. The whole change is read again
// if a person asks for the same commit or a deep review, or if the old commit is lost. Also if the change begins earlier
// now, because the pull request got another target branch: then it has commits that no review has read.
//
// @relation(REV-005, scope=function)
func (r *review) since(ctx context.Context, repository *mirror.Repository, head, before string) (string, error) {
	if head == r.job.Head || r.job.Deep || !repository.Has(ctx, head) {
		return "", nil
	}
	if before != r.base {
		common, err := repository.MergeBase(ctx, before, r.base)
		var git *mirror.Error
		if errors.As(err, &git) || err == nil && common != before { // what is not known for sure is read again
			return "", nil
		} else if err != nil {
			return "", err
		}
	}
	return head, nil
}

// openFindings of a review, each with the place where it was found first.
func openFindings(of *store.Earlier) (head, base string, findings json.RawMessage, err error) {
	var data struct {
		Head, Base string
		Findings   []map[string]any
	}
	decoder := json.NewDecoder(bytes.NewReader(of.Data))
	decoder.UseNumber()
	if err := decoder.Decode(&data); err != nil {
		return "", "", nil, fmt.Errorf("the review of job %d: %w", of.Job, err)
	}
	for number, one := range data.Findings {
		if one["origin"] == nil {
			one["origin"] = map[string]any{"job": of.Job, "number": number, "path": one["path"], "line": one["line"]}
		}
	}
	if data.Findings == nil {
		data.Findings = []map[string]any{}
	}
	findings, err = json.Marshal(data.Findings)
	return data.Head, data.Base, findings, err
}

// lead lets the engine work, and keeps the result.
func (r *review) lead(ctx context.Context, repository *mirror.Repository, task engine.Job) error {
	result, err := r.session(ctx, repository, task)
	if err != nil {
		return err
	}
	if result.Skip != "" {
		return skipped(result.Skip)
	}
	return r.keep(ctx, result)
}

// session of the engine for one task.
func (r *review) session(ctx context.Context, repository *mirror.Repository, task engine.Job) (*engine.Result, error) {
	pack, size, err := repository.Pack(ctx, task.Base, task.Head, task.Since)
	if err != nil {
		return nil, err
	}
	defer pack.Close()
	task.Pack = size
	within, cancel := context.WithTimeout(ctx, longest)
	defer cancel()
	connection, err := r.worker.dial(within, r.socket)
	if errors.Is(err, errDown) { // such as during its restart. That is no failure of this review, and another worker can take it
		return nil, &engine.Pause{Until: r.worker.Now().Add(idle), Reason: errDown.Error()}
	} else if err != nil {
		return nil, err
	}
	return engine.Run(within, connection, task, pack, engine.Policy{Model: r.kept.Model, Effort: r.settings.Effort, Hour: task.CacheHour}, r)
}

// keep the result, and let the publisher write it if the repository gets one.
func (r *review) keep(ctx context.Context, result *engine.Result) error {
	w, job := r.worker, r.job
	publishes, err := w.repositories().Publishes(ctx, r.repository)
	if err != nil {
		return err
	}
	shown, err := json.Marshal(publish.Settings{Language: r.settings.Language, Overruled: r.settings.Overruled, Unknown: r.settings.Unknown})
	if err != nil {
		return err
	}
	if err := w.Store.KeepReview(ctx, job.Lease, store.Review{Base: r.base, Unread: r.plan.Unread, Findings: result.Findings, Model: r.kept.Model,
		Lines: result.Lines, Data: result.Review, Text: result.Text, Settings: shown, Guide: string(result.Guide)}, publishes, w.Now()); err != nil {
		return err
	}
	slog.Info("reviewed", "job", job.Job, "name", r.label, "findings", result.Findings)
	return nil
}

// Plan decides whether the review begins now, before it costs anything.
func (r *review) Plan(ctx context.Context, plan engine.Plan) (map[string]string, error) {
	switch r.step {
	case engine.Combine:
		return r.worker.Store.Texts(ctx, r.settings.Language)
	case engine.Review: // the limits have let the part begin already
		return r.texts(ctx)
	}
	if err := r.agree(ctx, plan); err != nil {
		return nil, err
	}
	return r.texts(ctx)
}

func (r *review) agree(ctx context.Context, plan engine.Plan) error {
	w, job := r.worker, r.job
	if plan.Unread == nil {
		plan.Unread = []string{}
	}
	r.plan = plan
	if !r.settings.AfterPush && !job.Requested && r.earlier != nil {
		return skipped("reviews after a push are switched off")
	}
	if plan.Skip != "" {
		return skipped(plan.Skip)
	}
	if r.pull != nil { // the last reason to wait, so it promises no review that would be skipped
		if err := r.waitForMerge(); err != nil {
			return err
		}
	}
	if plan.Free {
		return nil
	}
	dollars, err := r.estimate(ctx, plan.Lines)
	if err != nil {
		return err
	}
	limits := r.payer.Limits
	if r.budget != nil {
		limits.Also = append(slices.Clone(limits.Also), *r.budget)
	}
	verdict, err := w.Store.Begin(ctx, job.Lease, dollars, limits, w.Now())
	if err != nil {
		return err
	}
	if verdict.Window == rights.BudgetName && !verdict.Held { // nobody waits for the next month
		return refused(verdict.Reason)
	}
	if !verdict.Start && verdict.Ready.IsZero() {
		return &notReviewed{state: "refused", reason: verdict.Reason, limit: true, hard: verdict.Hard}
	}
	if !verdict.Start {
		return &engine.Pause{Until: verdict.Ready, Reason: verdict.Reason, Limit: true, Hard: verdict.Hard}
	}
	if r.begun {
		return nil
	}
	slog.Info("a review starts", "job", job.Job, "name", r.label, "model", r.kept.Model, "batches", r.batched(), "lines", plan.Lines, "estimate", dollars)
	return w.Store.Keep(ctx, job.Lease, r.kept)
}

func (r *review) estimate(ctx context.Context, lines int) (money.Money, error) {
	sizes, err := r.worker.Store.Sizes(ctx, r.kept.Model)
	if err != nil {
		return 0, err
	}
	earlier := make([]model.Done, len(sizes))
	for i, one := range sizes {
		earlier[i] = model.Done(one)
	}
	dollars, err := model.Estimate(r.kept.Model, lines, earlier)
	if r.batched() {
		dollars = model.InBatch(dollars)
	}
	return dollars, err
}

// waitForMerge puts the review off while there is a merge conflict. Its solution would need another review. A push
// replaces the job, but a conflict can also end without one, when the target branch changes.
//
// @relation(REV-089, scope=function)
func (r *review) waitForMerge() error {
	w, now := r.worker, r.worker.Now()
	if r.pull.Conflict == nil {
		first, _ := w.unknown.LoadOrStore(r.job.Job, now)
		if now.Sub(first.(time.Time)) < conflictPatience {
			return &engine.Pause{Until: now.Add(conflictUnknown), Reason: r.job.Reason}
		}
	}
	w.unknown.Delete(r.job.Job)
	if r.pull.Conflict == nil || !*r.pull.Conflict {
		return nil
	}
	return &engine.Pause{Until: now.Add(conflictPoll), Reason: conflict}
}

// Message is asked and paid by the payer.
func (r *review) Message(ctx context.Context, request *engine.Request) (*engine.Answer, error) {
	if r.plan.Free {
		return nil, fmt.Errorf("%w: a request in a review without the model", engine.ErrBroken)
	}
	return r.payer.Message(ctx, request)
}

// Check lets the container with the analysers work.
func (r *review) Check(ctx context.Context, check engine.Check) (json.RawMessage, error) {
	// The time for an answer begins when it is the turn of this job, and not while it waits for other reviews.
	r.worker.checking.Lock()
	defer r.worker.checking.Unlock()
	return engine.Checkers(r.worker.Settings.Checkers).Check(ctx, check)
}

// List fetches a list into the folder of the analysers.
func (r *review) List(ctx context.Context, name string) (string, error) {
	day, err := r.worker.Lists.Refresh(ctx, name)
	if err != nil && ctx.Err() == nil {
		return "", engine.Refused(err.Error())
	}
	return day, err
}

// Progress is only for people, so a problem with it does not end a review.
func (r *review) Progress(ctx context.Context, progress engine.Progress) error {
	if r.batches { // the steps of several parts would be mixed up
		return nil
	}
	data, err := json.Marshal(progress)
	if err == nil {
		err = r.worker.Store.KeepProgress(ctx, r.job.Lease, data)
	}
	if errors.Is(err, store.ErrLeaseLost) {
		return err
	}
	if err != nil {
		slog.Warn("no progress", "job", r.job.Job, "error", err)
	}
	return nil
}

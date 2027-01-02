// Package worker takes jobs from the queue and lets the engine review them in its sandbox.
//
// @relation(REV-903, REV-022, scope=file)
package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/command"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/engine"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/lists"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/mirror"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/rights"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/run"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/texts"
)

const (
	idle     = 5 * time.Second  // between two looks into an empty queue
	lease    = 10 * time.Minute // without a sign of life
	signs    = 2 * time.Minute
	noticed  = 5 * time.Second  // the same for whole repositories, which somebody can stop at once
	settling = 10 * time.Minute // between two looks at batches that were taken back
	longest  = 3 * time.Hour    // of one attempt
	longWait = 15 * time.Minute // from which a pull request is told that its review waits for a limit
)

// Until the next attempt after a failure.
var retries = []time.Duration{5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour}

// Platform is what a worker needs of one.
type Platform interface {
	Number(ctx context.Context, name string) (int64, error)
	Access(ctx context.Context, name string) (platform.Access, error)
	Pull(ctx context.Context, name string, number int) (platform.Pull, error)
	NewestCommit(ctx context.Context, name, branch string) (string, error)
	OwnName(ctx context.Context) (string, error)
	File(ctx context.Context, name, path string) (content string, exists bool, err error)
}

// Worker reviews. Several of its loops can run side by side.
type Worker struct {
	Settings config.Settings
	Platform Platform
	Store    *store.Store
	Claude   engine.Claude
	Mirror   *mirror.Mirror
	Lists    *lists.Lists
	Now      func() time.Time
	checking sync.Mutex // the container with the analysers takes one job after the other
	down     sync.Map   // sockets that did not answer the last time
	unknown  sync.Map   // jobs for which the platform has not told yet whether there is a conflict, and since when
}

func (w *Worker) repositories() rights.Repositories {
	return rights.NewRepositories(w.Settings, w.Store)
}

// Run works until the context ends, with as many reviews side by side as there are engines. Each has a container of its
// own, and these are their sockets.
func (w *Worker) Run(ctx context.Context, engines []string) {
	var all sync.WaitGroup
	for _, socket := range engines {
		all.Go(func() {
			isMissing := false
			for ctx.Err() == nil {
				// Without its container, this loop would only take the reviews away from the others.
				if err := w.isThere(ctx, socket); err != nil {
					if !isMissing && ctx.Err() == nil {
						slog.Error("a container for reviews is missing", "socket", socket, "error", err)
					}
					isMissing = true
					rest(ctx, idle)
					continue
				}
				isMissing = false
				worked, err := w.Next(ctx, socket)
				if err != nil && ctx.Err() == nil {
					slog.Error("the queue", "error", err)
				}
				if !worked || err != nil {
					rest(ctx, idle)
				}
			}
		})
	}
	all.Go(func() {
		for ctx.Err() == nil {
			if err := engine.Settle(ctx, w.Store, w.Claude, w.Now()); err != nil && ctx.Err() == nil {
				slog.Warn("batches that were taken back", "error", err)
			}
			rest(ctx, settling)
		}
	})
	all.Wait()
}

// errDown is why nothing begins without its container. Its address is only in the log, because pull requests show the reason.
var errDown = errors.New("the sandbox for reviews does not answer")

// dial the container for reviews. Every connection lets it begin to work.
func (w *Worker) dial(ctx context.Context, socket string) (net.Conn, error) {
	connection, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err == nil {
		w.down.Delete(socket)
		return connection, nil
	}
	if ctx.Err() != nil {
		return nil, err
	}
	if _, known := w.down.LoadOrStore(socket, true); !known {
		slog.Warn(errDown.Error(), "socket", socket, "error", err)
	}
	return nil, errDown
}

// isThere says whether a container can work. After one has not answered, a file that it has left behind is no proof.
func (w *Worker) isThere(ctx context.Context, socket string) error {
	if _, err := os.Stat(socket); err != nil {
		return err
	}
	if _, isDown := w.down.Load(socket); !isDown {
		return nil
	}
	connection, err := w.dial(ctx, socket)
	if err != nil {
		return err
	}
	return connection.Close()
}

func rest(ctx context.Context, pause time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(pause):
	}
}

// Next does one job. Gives false if none is ready.
func (w *Worker) Next(ctx context.Context, socket string) (bool, error) {
	if worked, err := w.describe(ctx, socket); worked || err != nil { // short, and a person waits for it
		return worked, err
	}
	job, err := w.Store.Claim(ctx, w.Now(), lease)
	if job == nil || err != nil {
		return false, err
	}
	within, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	pause := signs
	if job.Number == 0 {
		pause = noticed
	}
	go w.stayAlive(within, cancel, job.Lease, pause)
	about := &review{worker: w, job: job, label: fmt.Sprintf("repository %d", job.Repository), socket: socket}
	failed := run.Safely("worker", func() error { return about.run(within) }, "job", job.Job)
	if cause := context.Cause(within); cause != nil && ctx.Err() == nil {
		failed = cause
	}
	// What is known by now has to reach the database, also if the service stops.
	last, done := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer done()
	if job.Number == 0 {
		return true, about.endWhole(last, ctx.Err() != nil, failed)
	}
	return true, about.end(last, ctx.Err() != nil, failed)
}

// stayAlive ends the work if another worker has the job.
func (w *Worker) stayAlive(ctx context.Context, lost context.CancelCauseFunc, held store.Lease, pause time.Duration) {
	for {
		rest(ctx, pause)
		if ctx.Err() != nil {
			return
		}
		if err := w.Store.Alive(ctx, held, w.Now(), lease); errors.Is(err, store.ErrLeaseLost) {
			lost(err)
			return
		} else if err != nil && ctx.Err() == nil {
			slog.Warn("no sign of life", "error", err)
		}
	}
}

// notReviewed is no error, but the reason why there is no review.
type notReviewed struct {
	state  string
	reason string
	limit  bool // a command with "force" can help, except if the limit is hard
	hard   bool
}

func (n *notReviewed) Error() string { return n.reason }

func skipped(reason string) error { return &notReviewed{state: "skipped", reason: reason} }

func refused(reason string) error { return &notReviewed{state: "refused", reason: reason} }

// end writes down how it went. stopped: the service ends, which is no failure.
func (r *review) end(ctx context.Context, stopped bool, failed error) error {
	w, job, log := r.worker, r.job, slog.With("job", r.job.Job, "name", r.label)
	var decision *notReviewed
	var pause *engine.Pause
	switch {
	case failed == nil:
		return nil
	case errors.Is(failed, store.ErrLeaseLost):
		log.Info("another worker has the job, or a newer one replaced it")
		return nil
	case errors.As(failed, &decision):
		log.Info("no review", "state", decision.state, "reason", decision.reason)
		if err := r.finish(ctx, decision); err != nil {
			return err
		}
		if decision.reason == store.Paused {
			// Only automatic reviews are made up for. The others can belong to a closed pull request.
			if job.Requested {
				return r.tell(ctx, false, false, "ClawDigger is paused for this repository and has not carried out the command. "+
					"Write it again when the pause ends.")
			}
			return r.tell(ctx, false, false, "ClawDigger is paused for this repository. When the pause ends, it looks at this pull request by itself.")
		}
		if job.Requested || decision.state == "refused" {
			return r.tell(ctx, decision.limit, decision.hard, "No review: {}.", decision.reason)
		}
		return nil
	case stopped:
		return w.Store.Postpone(ctx, job.Lease, w.Now(), job.Reason)
	case errors.As(failed, &pause) && !pause.API:
		return r.pause(ctx, pause)
	}
	log.Error("the review failed", "error", failed, "attempt", job.Attempts+1)
	if job.Attempts < len(retries) {
		return w.Store.Retry(ctx, job.Lease, w.Now().Add(retries[job.Attempts]), failed.Error())
	}
	if err := w.Store.Finish(ctx, job.Lease, "failed", failed.Error()); err != nil || !job.Requested {
		return err
	}
	return r.tell(ctx, false, false, "No review: {}.", "it has failed several times, the log of the service says why")
}

func (r *review) finish(ctx context.Context, decision *notReviewed) error {
	if decision.state == "skipped" && r.plan.Same {
		return r.worker.Store.KeepSame(ctx, r.job.Lease, r.base, r.plan.Unread, decision.reason)
	}
	return r.worker.Store.Finish(ctx, r.job.Lease, decision.state, decision.reason)
}

// pause lets the job wait for a limit, a batch or the end of a conflict.
func (r *review) pause(ctx context.Context, pause *engine.Pause) error {
	w, job := r.worker, r.job
	if pause.Until.IsZero() { // in the middle of a review, only a hard limit can do this
		if err := w.Store.Finish(ctx, job.Lease, "refused", pause.Reason); err != nil {
			return err
		}
		return r.tell(ctx, true, true, "No review: {}.", pause.Reason)
	}
	slog.Info("waits", "job", job.Job, "name", r.label, "reason", pause.Reason, "until", pause.Until)
	reason := pause.Reason
	if pause.Limit {
		reason = store.LimitMark + reason
	}
	if reason == conflict {
		if err := w.Store.Forgive(ctx, job.Lease); err != nil {
			return err
		}
	}
	if err := w.Store.Postpone(ctx, job.Lease, pause.Until, reason); err != nil {
		return err
	}
	left := pause.Until.Sub(w.Now())
	if !pause.Limit || strings.HasPrefix(job.Reason, store.LimitMark) || left <= longWait {
		return nil
	}
	return r.tell(ctx, true, pause.Hard, "The review waits about {} h: {}.", int(math.Ceil(left.Hours())), pause.Reason)
}

// tell writes into the pull request why there is no review, or not yet. The review of the next push meets the same limit,
// which is not told again. Who asks for a review always gets the answer.
//
// @relation(REV-051, scope=function)
func (r *review) tell(ctx context.Context, limit, hard bool, text string, values ...any) error {
	w, job := r.worker, r.job
	if r.repository == "" || job.Number == 0 {
		return nil
	}
	if publishes, err := w.repositories().Publishes(ctx, r.repository); !publishes || err != nil {
		return err
	}
	language := r.language
	if language == "" { // it has ended before its settings were read
		language = w.Language(ctx, r.repository)
	}
	translated, err := w.Store.Texts(ctx, language)
	if err != nil {
		return err
	}
	t := texts.New(language, translated)
	for i, value := range values {
		if one, ok := value.(string); ok {
			values[i] = plain(one)
		}
	}
	answer := t.Say(text, values...)
	if limit && !hard {
		own, err := w.Platform.OwnName(ctx)
		if err != nil {
			return err
		}
		order := command.Command{Name: "review", Deep: job.Deep, Force: true}
		answer += " " + t.Say("`{}` starts it all the same.", "@"+strings.TrimSuffix(own, "[bot]")+" "+order.String())
	}
	if limit {
		return w.Store.AddNoteOnce(ctx, job.Repository, job.Number, text, answer, job.Requested, w.Now())
	}
	return w.Store.AddNote(ctx, job.Repository, job.Number, answer, w.Now())
}

// Language of a repository now, by the settings file of its default branch.
func (w *Worker) Language(ctx context.Context, name string) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second) // the note itself still needs some time
	defer cancel()
	for _, path := range config.Files {
		content, exists, err := w.Platform.File(ctx, name, path)
		if err == nil && !exists {
			continue
		}
		if err == nil {
			var settings config.Review
			if settings, err = w.Settings.ForRepository(path, content); err == nil {
				return settings.Language
			}
		}
		slog.Warn("a note is written in the usual language", "repository", name, "error", err)
		break
	}
	return w.Settings.Review.Language
}

// plain keeps what a text from elsewhere could do in a comment: mention people, format, or add a line.
func plain(text string) string {
	return strings.NewReplacer("\n", " ", "\r", " ", "@", "@\u200b", "`", "'", "<", "‹", ">", "›", "[", "(", "]", ")", "#", "#\u200b").Replace(text)
}

// Package intake looks at the platform: it finds pull requests to review, carries out commands in comments, and gives and
// takes back approvals. It neither reads code nor asks a model, apart from the settings file of a repository.
//
// @relation(REV-002, scope=file)
package intake

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/approval"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/github"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/life"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/order"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/rights"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/run"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/texts"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/wake"
)

const (
	// Between two looks for webhooks.
	wakePoll = 5 * time.Second
	// Between two regular looks at a repository as long as webhooks arrive. GitHub does not repeat a lost one.
	fallbackPoll = 10 * time.Minute
	// After the last webhook from which the service relies on its own looks again.
	webhooksTrusted = 24 * time.Hour
	// Until the settings and the number of a repository are read again.
	settingsAge = 10 * time.Minute
)

// Until the next attempt to write an answer after a failure.
var retries = []time.Duration{5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour}

// Reasons of jobs without a review.
const (
	closed = store.Closed
	paused = store.Paused
	draft  = store.Draft
	moved  = store.Moved
)

// Platform is what the intake needs of one.
type Platform interface {
	approval.Platform
	Number(ctx context.Context, name string) (int64, error)
	OpenPulls(ctx context.Context, name string) ([]platform.Pull, error)
	Pull(ctx context.Context, name string, number int) (platform.Pull, error)
	File(ctx context.Context, name, path string) (content string, exists bool, err error)
	NewestCommit(ctx context.Context, name, branch string) (string, error)
	Group(ctx context.Context, name, login string, account int64) (string, error)
	Comments(ctx context.Context, name string, number int) ([]platform.Post, error)
	Spoken(ctx context.Context, name, since string) ([]platform.Spoken, error)
	Remarks(ctx context.Context, name string, number int) ([]platform.Placed, error)
	CloseConversation(ctx context.Context, name, conversation string) error
	WriteComment(ctx context.Context, name string, number int, text string, replaces int64) error
	RewriteReview(ctx context.Context, name string, number int, review int64, text string) error
	MarkSeen(ctx context.Context, name string, comment int64) error
	Approvals(ctx context.Context, name string, number int) ([]platform.Approval, error)
	Approve(ctx context.Context, name string, number int, commit, text string) error
	ProposeFile(ctx context.Context, name, path, text, branch, title, body string) (string, error)
	Dismiss(ctx context.Context, name string, number int, review int64, reason string) error
}

// place is a pull request of a repository.
type place struct {
	repository int64
	number     int
}

// known is what is remembered of a repository until it is read again.
type known struct {
	id       int64
	until    time.Time
	settings *config.Review // nil: never readable so far
	read     time.Time      // from when on the settings are read again
	look     time.Time      // not before, zero: at the next round
	woken    time.Time      // the last webhook
	setup    time.Time      // from when on the settings file is looked for again
}

// Intake works for one goroutine.
type Intake struct {
	settings     config.Settings
	platform     Platform
	store        *store.Store
	repositories rights.Repositories
	people       rights.People
	queue        order.Queue
	notes        wake.Folder
	now          func() time.Time

	known     map[string]*known
	decided   map[place]string // what the log has said about approvals
	seen      map[place]string // commits that the early look at approvals is done with
	unmarked  map[int64]string // texts for withdrawn approvals that the platform did not take yet
	wakeError bool             // was reported
}

// New intake. now is the clock.
func New(settings config.Settings, p Platform, s *store.Store, now func() time.Time) *Intake {
	return &Intake{
		settings: settings, platform: p, store: s, now: now, people: rights.People{Store: s}, notes: wake.Folder(settings.Wake),
		repositories: rights.NewRepositories(settings, s), queue: order.Queue{Platform: p, Store: s, Now: now},
		known: map[string]*known{}, decided: map[place]string{}, seen: map[place]string{}, unmarked: map[int64]string{},
	}
}

// Run until the context ends.
func (i *Intake) Run(ctx context.Context) {
	poll := time.NewTicker(time.Duration(i.settings.PollSeconds) * time.Second)
	defer poll.Stop()
	soon := time.NewTicker(wakePoll)
	defer soon.Stop()
	i.Poll(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
			i.Poll(ctx)
		case <-soon.C:
			i.Wake(ctx)
			i.WriteNotes(ctx)
		}
	}
}

// safely lets the other repositories go on, whatever happens in one.
func safely(name string, work func() error) error {
	return run.Safely("intake", work, "repository", name)
}

// Poll is the regular look at every repository. If webhooks arrive for one, the platform is asked less often.
//
// @relation(REV-123, scope=function)
func (i *Intake) Poll(ctx context.Context) {
	for _, name := range i.active(ctx) {
		_, isPaused, err := i.repositories.PausedSince(ctx, name) // no webhook tells the end of a pause
		if isPaused || err != nil || !i.now().Before(i.of(name).look) {
			i.look(ctx, name, false)
		}
		if about := i.of(name); !i.now().Before(about.setup) {
			about.setup = i.now().Add(setupAge)
			if err := safely(name, func() error { return i.setUp(ctx, name) }); err != nil && ctx.Err() == nil {
				slog.Warn("the settings file is not looked for", "repository", name, "error", err)
			}
		}
	}
	if ctx.Err() == nil {
		if err := i.store.Sign(ctx, life.Poll, i.now()); err != nil {
			slog.Error("no sign of life", "error", err)
		}
	}
}

// Wake looks at once at the repositories that a webhook has named.
//
// @relation(REV-022, REV-123, scope=function)
func (i *Intake) Wake(ctx context.Context) {
	active := i.active(ctx)
	_ = i.notes.DropOthers(active) // reported below, as soon as a note matters
	for _, name := range active {
		named, err := i.notes.Take(name)
		if err != nil { // the note would stay there and start a look again and again
			if !i.wakeError {
				slog.Error("webhooks have no effect, see the volume wake in compose.yml", "error", err)
			}
			i.wakeError = true
			continue
		}
		if named {
			i.of(name).woken = i.now()
			// The regular look comes once more soon, in case the lists of the platform were older than the webhook.
			i.look(ctx, name, true)
		}
	}
}

func (i *Intake) active(ctx context.Context) []string {
	active, err := i.repositories.Active(ctx)
	if err != nil {
		slog.Error("the repositories of the web page are not readable", "error", err)
	}
	return active
}

func (i *Intake) of(name string) *known {
	found := i.known[name]
	if found == nil {
		found = &known{}
		i.known[name] = found
	}
	return found
}

// look at one repository. With again, the next look comes at the usual pace.
func (i *Intake) look(ctx context.Context, name string, again bool) {
	about := i.of(name)
	about.look = time.Time{} // after any failure, the next round asks again
	var settled bool
	err := safely(name, func() (err error) {
		settled, err = i.lookAt(ctx, name)
		return err
	})
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("the look at a repository failed", "repository", name, "error", err)
		}
		return
	}
	if settled && !again && i.now().Sub(about.woken) < webhooksTrusted {
		about.look = i.now().Add(fallbackPoll)
	}
}

// lookAt gives whether nothing is left that only another look finds.
func (i *Intake) lookAt(ctx context.Context, name string) (settled bool, err error) {
	pulls, err := i.platform.OpenPulls(ctx, name)
	if err != nil {
		return false, err
	}
	var number int64
	if len(pulls) > 0 {
		number = pulls[0].RepositoryNumber
	}
	id, err := i.identify(ctx, name, number)
	if err != nil {
		return false, err
	}
	publishes, err := i.repositories.Publishes(ctx, name)
	if err != nil {
		return false, err
	}
	if publishes { // first, because the rest takes long or can fail
		if err := i.takeBackOld(ctx, name, id, pulls); err != nil {
			return false, err
		}
	}
	settled, err = i.find(ctx, name, id, pulls)
	if err != nil || !publishes {
		return settled, err
	}
	if err := i.listen(ctx, name, id); err != nil {
		return false, err
	}
	followed, err := i.follow(ctx, name, id, pulls)
	if err != nil {
		return false, err
	}
	approved, err := i.approve(ctx, name, id, pulls) // last, because a changed list counts
	return settled && followed && approved, err
}

// identify a repository by its number on the platform. number is the one that an answer has just named, 0: none. So the
// data of a repository never goes to another one that has taken over its name.
func (i *Intake) identify(ctx context.Context, name string, number int64) (int64, error) {
	about := i.of(name)
	if number == 0 {
		if about.id != 0 && i.now().Before(about.until) {
			return about.id, nil
		}
		var err error
		if number, err = i.platform.Number(ctx, name); err != nil {
			return 0, err
		}
	}
	id, _, err := i.store.See(ctx, i.settings.URL, number, name, i.now())
	if err != nil {
		return 0, err
	}
	if about.id != 0 && about.id != id {
		slog.Warn("this name belongs to another repository now, which begins anew", "repository", name)
		about.settings, about.read = nil, time.Time{}
	}
	about.id, about.until = id, i.now().Add(settingsAge)
	return id, nil
}

// verify that the name still belongs to this repository, before its data is used for something that somebody writes or
// reads there.
func (i *Intake) verify(ctx context.Context, name string, id int64) error {
	number, err := i.platform.Number(ctx, name)
	if err != nil {
		return err
	}
	return i.same(ctx, name, id, number)
}

// same is an error if the number that the platform has just named is that of another repository.
func (i *Intake) same(ctx context.Context, name string, id, number int64) error {
	now, err := i.identify(ctx, name, number)
	if err == nil && now != id {
		err = fmt.Errorf("%s: %w", name, errOther)
	}
	return err
}

// find pull requests that need a review. settled: nothing is left that only another look finds.
//
// @relation(REV-001, REV-119, scope=function)
func (i *Intake) find(ctx context.Context, name string, id int64, pulls []platform.Pull) (settled bool, err error) {
	if first, err := i.firstLook(ctx, name, id, pulls); first || err != nil {
		return err == nil, err
	}
	open := make([]int, 0, len(pulls))
	for _, pull := range pulls {
		open = append(open, pull.Number)
	}
	dropped, err := i.store.DropWaiting(ctx, id, open, closed)
	if err != nil {
		return false, err
	}
	for _, number := range dropped {
		slog.Info("no review", "repository", name, "number", number, "reason", closed)
	}
	_, isPaused, err := i.repositories.PausedSince(ctx, name)
	if err != nil {
		return false, err
	}
	settled = !isPaused
	for _, pull := range pulls {
		done, err := i.consider(ctx, name, id, pull, isPaused)
		if err != nil {
			return false, err
		}
		settled = settled && done
	}
	return settled, nil
}

// firstLook leaves out what is open when the service starts, or when somebody has activated the repository.
//
// @relation(REV-128, scope=function)
func (i *Intake) firstLook(ctx context.Context, name string, id int64, pulls []platform.Pull) (first bool, err error) {
	about, err := i.store.Known(ctx, i.settings.URL, name)
	if err != nil {
		return false, err
	}
	if about.Anew {
		if err := i.store.Forget(ctx, id); err != nil {
			return false, err
		}
	}
	if looked, err := i.store.Looked(ctx, id); looked || err != nil {
		return false, err
	}
	orders := []store.Order{}
	for _, pull := range pulls {
		orders = append(orders, store.Order{Number: pull.Number, Head: pull.Head, Target: pull.Base, Title: pull.Title, Ready: i.now()})
	}
	if err := i.store.FirstLook(ctx, id, orders, i.now()); err != nil {
		return false, err
	}
	slog.Info("open pull requests are left out", "repository", name, "count", len(pulls))
	return true, nil
}

// consider one pull request. false: another look has to find a push during its review.
func (i *Intake) consider(ctx context.Context, name string, id int64, pull platform.Pull, isPaused bool) (settled bool, err error) {
	latest, err := i.store.Latest(ctx, id, pull.Number)
	if err != nil {
		return false, err
	}
	// A review that runs is finished first. The next look then finds the push.
	settled = latest == nil || latest.Head == pull.Head || latest.State != "running"
	quiet := i.now().Add(time.Duration(i.settings.QuietMinutes) * time.Minute)
	if latest != nil {
		if latest.Head == pull.Head && latest.State == "skipped" && goesOn(*latest, pull, isPaused) {
			return settled, i.store.Resume(ctx, latest.ID, quiet)
		}
		if latest.State == "before" || latest.State == "running" {
			return settled, nil
		}
	}
	if pull.Draft || latest != nil && latest.Head == pull.Head && latest.State != "superseded" {
		return settled, nil
	}
	if known, err := i.store.SettleOn(ctx, id, pull.Number, pull.Head); known || err != nil {
		return settled, err
	}
	allowed, group, err := i.mayBeReviewed(ctx, name, pull)
	if err != nil {
		return false, err
	}
	order := store.Order{Ready: quiet, Group: group}
	if !allowed {
		order.Skip = pull.Author + " is not allowed to start reviews"
	} else if isPaused {
		order.Skip = paused
	}
	_, isNew, err := i.queue.Add(ctx, name, id, pull, order)
	if err != nil {
		return false, err
	}
	// Once per pull request, and not again for every push.
	if isNew && order.Skip == paused && (latest == nil || latest.Reason != paused) {
		if publishes, err := i.repositories.Publishes(ctx, name); !publishes || err != nil {
			return settled, err
		}
		t, err := i.texts(ctx, name)
		if err != nil {
			return false, err
		}
		return settled, i.store.AddNote(ctx, id, pull.Number, t.Say("ClawDigger is paused for this repository. When the pause ends, "+
			"it looks at this pull request by itself."), i.now())
	}
	return settled, nil
}

// goesOn: the pull request was opened again, or is no draft or not paused any more.
func goesOn(latest store.Seen, pull platform.Pull, isPaused bool) bool {
	switch latest.Reason {
	case closed, moved:
		return true
	case draft:
		return !pull.Draft
	case paused:
		return !isPaused && !pull.Draft && !latest.Requested
	}
	return false
}

// mayBeReviewed also gives the group of the author.
//
// @relation(REV-020, REV-031, scope=function)
func (i *Intake) mayBeReviewed(ctx context.Context, name string, pull platform.Pull) (allowed bool, group string, err error) {
	if i.people.IsBlocked(ctx, i.settings.Block, pull.AuthorID, pull.Author) {
		return false, "", nil
	}
	named := i.people.IsListed(ctx, i.settings.Allow, pull.AuthorID, pull.Author)
	if !named && len(i.settings.Authors) == 0 {
		return false, "", nil
	}
	group, err = i.platform.Group(ctx, name, pull.Author, pull.AuthorID)
	return err == nil && (named || contains(i.settings.Authors, group)), group, err
}

func contains(groups []string, group string) bool {
	for _, one := range groups {
		if one == group && group != "" {
			return true
		}
	}
	return false
}

// lastRead gives the settings of the default branch. If they are not readable, the last ones count, nil: there are none.
//
// @relation(REV-106, scope=function)
func (i *Intake) lastRead(ctx context.Context, name string) *config.Review {
	about := i.of(name)
	if i.now().Before(about.read) {
		return about.settings
	}
	about.read = i.now().Add(settingsAge)
	found, err := i.readSettings(ctx, name)
	if err != nil {
		slog.Warn("language and approvals stay as they are", "repository", name, "error", err)
		return about.settings
	}
	about.settings = &found
	return about.settings
}

func (i *Intake) readSettings(ctx context.Context, name string) (config.Review, error) {
	for _, path := range config.Files {
		content, exists, err := i.platform.File(ctx, name, path)
		if err != nil {
			return config.Review{}, err
		}
		if exists {
			return i.settings.ForRepository(path, content)
		}
	}
	return i.settings.Review, nil
}

// texts for answers, in the language of the repository.
func (i *Intake) texts(ctx context.Context, name string) (texts.Texts, error) {
	language := "English"
	if settings := i.lastRead(ctx, name); settings != nil {
		language = settings.Language
	}
	translated, err := i.store.Texts(ctx, language)
	return texts.New(language, translated), err
}

// follow lets a list of findings be written again after somebody has closed or opened a conversation. This asks no model.
//
// A review that waits for further pushes comes sooner if every open finding has an answer. No webhook tells of one, so
// settled says whether nothing is left that only another look finds.
//
// @relation(REV-054, REV-071, scope=function)
func (i *Intake) follow(ctx context.Context, name string, id int64, pulls []platform.Pull) (settled bool, err error) {
	settled = true
	soon := i.now().Add(time.Duration(i.settings.QuietMinutesAnswered) * time.Minute)
	for _, pull := range pulls {
		shown, waiting, err := i.store.LastList(ctx, id, pull.Number)
		if err != nil {
			return false, err
		}
		if shown == nil || shown.Conversations != nil && len(shown.Conversations) == 0 {
			if waiting { // the answers can only be looked at once the list is written
				later, err := i.store.Shorten(ctx, id, pull.Number, soon, false)
				if err != nil {
					return false, err
				}
				settled = settled && !later
			}
			continue
		}
		changed := shown.Conversations == nil
		if !changed {
			talks, err := i.platform.Conversations(ctx, name, pull.Number)
			if err != nil {
				return false, err
			}
			later, err := i.store.Shorten(ctx, id, pull.Number, soon, answered(shown.Conversations, talks))
			if err != nil {
				return false, err
			}
			settled = settled && !later
			for comment, before := range shown.Conversations {
				changed = changed || talks[comment].Closed != before
			}
		}
		if changed {
			slog.Info("conversations were closed or opened, the list of findings is written again", "repository", name, "number", pull.Number)
			if err := i.store.WriteAgain(ctx, shown.Job, 0, false, i.now()); err != nil {
				return false, err
			}
		}
	}
	return settled, nil
}

// answered: somebody has replied in each of these conversations or closed it. This service never replies there. A comment
// that was deleted has no conversation any more and does not count. If none is left, nothing was answered.
func answered(comments map[int64]bool, talks map[int64]platform.Conversation) bool {
	some := false
	for comment := range comments {
		talk, exists := talks[comment]
		if exists && !talk.Closed && !talk.Answered {
			return false
		}
		some = some || exists
	}
	return some
}

// WriteNotes writes the answers that are ready.
//
// @relation(REV-022, scope=function)
func (i *Intake) WriteNotes(ctx context.Context) {
	for ctx.Err() == nil {
		note, err := i.store.NextNote(ctx, i.settings.URL, i.now())
		if err == nil && note != nil {
			err = i.writeNote(ctx, *note)
		}
		if err != nil {
			slog.Error("the answers are not readable", "error", err)
		}
		if err != nil || note == nil {
			return
		}
	}
}

func (i *Intake) writeNote(ctx context.Context, note store.Note) error {
	if publishes, err := i.repositories.Publishes(ctx, note.Repository); err != nil {
		return err
	} else if !publishes { // switched off since then
		return i.store.RemoveNote(ctx, note.ID)
	}
	err := i.writeOnce(ctx, note)
	if err != nil {
		if ctx.Err() != nil { // the service ends
			return ctx.Err()
		}
		if errors.Is(err, errOther) {
			return i.store.RemoveNote(ctx, note.ID)
		}
		slog.Error("an answer was not written", "repository", note.Repository, "number", note.Number, "error", err)
		if note.Attempts < len(retries) {
			return i.store.PostponeNote(ctx, note.ID, i.now().Add(retries[note.Attempts]))
		}
		return i.store.GiveUpNote(ctx, note)
	}
	return i.store.RemoveNote(ctx, note.ID)
}

// writeOnce: after an interruption, an answer that already stands in the pull request is not written again.
func (i *Intake) writeOnce(ctx context.Context, note store.Note) error {
	own, err := i.platform.OwnName(ctx)
	if err != nil {
		return err
	}
	standing, err := i.platform.Comments(ctx, note.Repository, note.Number)
	if err != nil {
		return err
	}
	for _, post := range standing {
		if post.Author == own && firstLine(post.Text) == firstLine(note.Text) {
			return nil
		}
	}
	if err := i.verify(ctx, note.Repository, note.RepositoryID); err != nil {
		return err
	}
	return i.platform.WriteComment(ctx, note.Repository, note.Number, note.Text, 0)
}

// refused are answers that another try soon does not change.
func refused(err error) bool {
	switch github.StatusOf(err) {
	case http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity:
		return true
	}
	return false
}

var errOther = errors.New("the name belongs to another repository now")

// pull asks for one pull request, and makes sure that it belongs to the same repository as before.
func (i *Intake) pull(ctx context.Context, name string, id int64, number int) (platform.Pull, error) {
	pull, err := i.platform.Pull(ctx, name, number)
	if err != nil {
		return pull, err
	}
	return pull, i.same(ctx, name, id, pull.RepositoryNumber)
}

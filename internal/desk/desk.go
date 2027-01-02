// Package desk takes orders from people on the web page and from programs with an access token, and decides about each of
// them. Nobody else can change what the service does.
//
// The web page and the API have a socket each, with only what they need. The API proves every order with the secret of a
// token. The web page names the person, and the desk checks whether that one may sign in.
//
// @relation(REV-099, REV-904, scope=file)
package desk

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/github"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/money"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/order"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/rights"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/view"
)

// Platform is what the desk needs of one.
type Platform interface {
	order.Platform
	DefaultCommit(ctx context.Context, name string) (string, error)
	Number(ctx context.Context, name string) (int64, error)
	Pull(ctx context.Context, name string, number int) (platform.Pull, error)
}

// Keys say in which repositories the GitHub App is installed.
type Keys interface {
	Repositories(ctx context.Context) (platform.Listing, error)
}

// Desk of the service.
type Desk struct {
	settings     config.Settings
	platform     Platform
	keys         Keys
	store        *store.Store
	now          func() time.Time
	repositories rights.Repositories
	people       rights.People
	tokens       rights.Tokens
	queue        order.Queue
	found        found
}

// found is how the last search for repositories went.
type found struct {
	mutex  sync.Mutex
	at     time.Time // of the last one that worked
	failed error
	others []string // accounts that have installed the app, but are not in the settings
}

// Requests that each side can have at the same time. So a flood from one of them does not stop the other.
const atOnce = 8

// New desk. now is the clock.
func New(settings config.Settings, p Platform, keys Keys, s *store.Store, now func() time.Time) *Desk {
	return &Desk{
		settings: settings, platform: p, keys: keys, store: s, now: now, repositories: rights.NewRepositories(settings, s), people: rights.People{Store: s},
		tokens: rights.NewTokens(settings, s, now), queue: order.Queue{Platform: p, Store: s, Now: now},
	}
}

// The orders.
const (
	pause      = "pause"
	resume     = "resume"
	activate   = "activate"
	deactivate = "deactivate"
	search     = "search"
	review     = "review"
	start      = "start"
	// Only for whole repositories.
	estimate = "estimate"
	goOn     = "continue"
	stop     = "stop"
)

// Order for a repository, or for a job with "start".
type Order struct {
	Name       string `json:"name"`
	Repository string `json:"repository,omitempty"`
	Number     int64  `json:"number,omitempty"` // of a pull request, or of the job for "start" and "stop"
	Deep       bool   `json:"deep,omitempty"`
	Quiet      bool   `json:"quiet,omitempty"` // activate without writing into pull requests
	// Only to start the review of a whole repository. Times are in seconds since 1970, 0: at once, or whenever it is ready.
	Batch      bool        `json:"batch,omitempty"`
	StartAt    int64       `json:"start_at,omitempty"`
	FinishBy   int64       `json:"finish_by,omitempty"`
	MaxDollars json.Number `json:"max_dollars,omitempty"`
	AtOnce     bool        `json:"at_once,omitempty"` // stop without finishing what has begun
}

// These cost money, or let automatic reviews begin that do. A token needs a budget for them.
var spending = map[string]bool{resume: true, activate: true, review: true, start: true}

const noBudget Refusal = "This costs money, or lets reviews begin that do, and this access token has no budget. Its owner can give it one on the web page."

// Refusal is an answer for the one who has asked. It never says more than that one may know.
type Refusal string

func (r Refusal) Error() string { return string(r) }

// missing is also the answer if it exists, so that nobody can find out what a token must not see.
const missing Refusal = view.Missing

// customer is who has given an order. Without a token, it is a person on the web page.
type customer struct {
	label string // for the log
	token *store.Token
	way   string // on which the token came
}

func (c customer) maySee(repository int64) bool {
	return c.token == nil || rights.MaySee(*c.token, repository)
}

// carryOut an order. Gives an answer, and the job if there is one.
func (d *Desk) carryOut(ctx context.Context, from customer, what Order) (answer string, job int64, err error) {
	var waiting store.Order
	var whole store.Offered
	var about store.Known
	switch what.Name {
	case search:
		return "The list of repositories is up to date.", 0, d.Search(ctx)
	case start, stop:
		if whole, err = d.store.WholeJob(ctx, what.Number); errors.Is(err, store.ErrUnknown) && what.Name == start {
			waiting, err = d.store.Startable(ctx, what.Number)
		}
		if errors.Is(err, store.ErrUnknown) {
			return "", 0, missing // the same as for one that a token must not see
		} else if err != nil {
			return "", 0, err
		}
		about, err = d.byID(ctx, max(whole.Repository, waiting.Repository))
	case pause, resume, activate, deactivate, review, estimate, goOn:
		about, err = d.store.Known(ctx, d.settings.URL, what.Repository)
	default:
		return "", 0, Refusal("This order is not known.")
	}
	if errors.Is(err, store.ErrUnknown) || err == nil && (!from.maySee(about.ID) || !about.Access && !about.IsActive() && !d.repositories.IsFixed(about.Name)) {
		return "", 0, missing
	} else if err != nil {
		return "", 0, err
	}
	active := about.IsActive() || d.repositories.IsFixed(about.Name)
	if what.Name == activate {
		return d.activate(ctx, about, active, what.Quiet)
	}
	if !active {
		return "", 0, Refusal("The repository is not active.")
	}
	switch what.Name {
	case deactivate:
		if d.repositories.IsFixed(about.Name) {
			return "", 0, Refusal("The repository stands in the settings of the service, so it can only be paused.")
		}
		return "The repository is not active any more.", 0, d.store.Deactivate(ctx, about.ID, d.now())
	case pause:
		return "The repository is paused.", 0, d.store.Pause(ctx, about.ID, d.now())
	case resume:
		return "The repository is not paused.", 0, d.store.EndPause(ctx, about.ID)
	case stop:
		return d.stopWhole(ctx, what)
	case estimate:
		return d.estimateWhole(ctx, about, what.Deep)
	case goOn:
		return d.continueWhole(ctx, about)
	case start:
		if whole.Repository != 0 {
			return d.startWhole(ctx, from, about, whole, what)
		}
		return d.review(ctx, from, about, waiting.Number, waiting.Deep, waiting.Head)
	}
	if what.Number <= 0 || what.Number > maxNumber {
		return "", 0, Refusal("This is no number of a pull request.")
	}
	return d.review(ctx, from, about, int(what.Number), what.Deep, "")
}

const maxNumber = 1 << 31

func (d *Desk) activate(ctx context.Context, about store.Known, active, quiet bool) (string, int64, error) {
	if active {
		return "", 0, Refusal("The repository is active already.")
	}
	choice := store.Publish
	if quiet {
		choice = store.Quiet
	}
	return "The repository is active.", 0, d.store.Activate(ctx, about.ID, choice)
}

// review of a pull request. head is the commit that somebody has seen, or empty.
//
// @relation(REV-072, REV-100, scope=function)
func (d *Desk) review(ctx context.Context, from customer, about store.Known, number int, deep bool, head string) (string, int64, error) {
	if !about.Paused.IsZero() {
		return "", 0, Refusal("The repository is paused.")
	}
	pull, err := d.platform.Pull(ctx, about.Name, number)
	if err != nil {
		return "", 0, err
	}
	if pull.RepositoryNumber != about.Number { // somebody else has taken over the name
		return "", 0, missing
	}
	if head != "" && pull.Head != head {
		return "", 0, Refusal("The pull request has another commit now, which gets a review of its own.")
	}
	payer, budget := "", (*store.Budget)(nil)
	if from.token != nil {
		payer = from.token.ID
		own := rights.Budget(*from.token, d.settings.Limits.MonthStartsOn)
		budget = &own
		besides := int64(0) // to go on with the same review takes nothing more from the budget
		if latest, err := d.store.Latest(ctx, about.ID, number); err != nil {
			return "", 0, err
		} else if order.GoesOn(latest, pull, deep) {
			besides = latest.ID
		}
		if left, err := d.store.Left(ctx, own, d.now(), besides); err != nil {
			return "", 0, err
		} else if left <= 0 {
			return "", 0, Refusal("The budget of this access token is used up for this month.")
		}
	}
	job, _, err := d.queue.Review(ctx, about.Name, about.ID, pull, store.Order{Deep: deep, Payer: payer, Way: from.way}, budget)
	var over *store.OverBudget
	if errors.As(err, &over) {
		return "", 0, Refusal(fmt.Sprintf("The rest of this review will cost about %s, and %s are left in the budget of the access token.", over.Needed, over.Left))
	}
	if err != nil {
		return "", 0, err
	}
	return fmt.Sprintf("The review of commit %.12s is ordered.", pull.Head), job, nil
}

// spent by a token in this month.
func (d *Desk) spent(ctx context.Context, token store.Token) (money.Money, error) {
	windows, err := d.store.Windows(ctx, store.Limits{MonthStartsOn: 1, Also: []store.Budget{rights.Budget(token, d.settings.Limits.MonthStartsOn)}}, d.now())
	if err != nil {
		return 0, err
	}
	for _, window := range windows {
		if window.Name == rights.BudgetName {
			return window.Used, nil
		}
	}
	return 0, errors.New("the budget of the token has no window")
}

func (d *Desk) byID(ctx context.Context, id int64) (store.Known, error) {
	_, _, name, err := d.store.Place(ctx, id)
	if err != nil {
		return store.Known{}, err
	}
	return d.store.Known(ctx, d.settings.URL, name)
}

// Search for the repositories in which the GitHub App is installed.
//
// @relation(REV-085, REV-906, scope=function)
func (d *Desk) Search(ctx context.Context) error {
	found, err := d.keys.Repositories(ctx)
	if err == nil {
		err = d.store.KeepInstalled(ctx, d.settings.URL, found.Found, d.now(), found.Failed...)
	}
	d.found.mutex.Lock()
	defer d.found.mutex.Unlock()
	if err == nil {
		d.found.at, d.found.others = d.now(), found.Others
		if len(found.Failed) > 0 {
			err = fmt.Errorf("GitHub gave no complete answer about %s, see the log of the broker", strings.Join(found.Failed, ", "))
		}
	}
	d.found.failed = err
	return err
}

// act carries out the order of a program, and keeps the result, which only its token can read.
func (d *Desk) act(ctx context.Context, token store.Token, way string, what Order) (store.Action, error) {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return store.Action{}, err
	}
	action := store.Action{ID: hex.EncodeToString(id), Token: token.ID, Way: way, Name: what.Name, State: "running"}
	if err := d.store.BeginAction(ctx, action, d.now()); err != nil {
		return store.Action{}, err
	}
	from := customer{label: "access token " + token.ID, token: &token, way: way}
	var err error
	action.Answer, action.Job, err = d.carryOut(ctx, from, what)
	action.State, action.Answer = outcome(action.Answer, err)
	d.log(from, what, action.State, err)
	return action, d.store.FinishAction(context.WithoutCancel(ctx), action)
}

// outcome of an order, in words that tell nothing about the inside of the service.
func outcome(answer string, err error) (state, text string) {
	var refusal Refusal
	switch {
	case err == nil:
		return "done", answer
	case errors.As(err, &refusal):
		return "refused", string(refusal)
	case github.IsLasting(err):
		return "refused", fmt.Sprintf("GitHub refused: %d", github.StatusOf(err))
	}
	return "failed", "This did not work. The log of the service says why."
}

func (d *Desk) log(from customer, what Order, state string, err error) {
	level := slog.LevelInfo
	if state == "failed" {
		level = slog.LevelError
	}
	slog.Log(context.Background(), level, "an order", "from", from.label, "name", what.Name, "repository", what.Repository, "number", what.Number, "state", state, "error", err)
}

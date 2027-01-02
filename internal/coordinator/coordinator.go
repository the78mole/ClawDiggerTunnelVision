// Package coordinator connects everything that decides: it looks at the platform, lets reviews run in their containers,
// writes their results, and takes orders. No process that reads the code of strangers is part of it.
//
// @relation(REV-022, REV-903, scope=file)
package coordinator

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/broker"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/claude"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/desk"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/engine"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/github"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/intake"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/keys"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/lists"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/mirror"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/publish"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/rights"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/run"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/version"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/worker"
)

const (
	searchPoll  = 10 * time.Minute // between two questions for the repositories of the GitHub App
	publishPoll = 5 * time.Second
	again       = time.Minute // after a bug
	languageAge = 10 * time.Minute
)

// Platform is what all parts together need of one.
type Platform interface {
	intake.Platform
	publish.Platform
	worker.Platform
	desk.Platform
}

// Outside is everything that does not run in this process.
type Outside struct {
	Platform Platform
	Keys     desk.Keys
	Claude   engine.Claude
	Lists    *lists.Lists
	Now      func() time.Time
}

// Connect to GitHub, and to Claude and the keys through the broker.
func Connect(settings config.Settings) Outside {
	asked := keys.New(settings.Broker)
	return Outside{
		Platform: github.NewClient(settings.URL, settings.AppID, asked), Keys: asked, Now: time.Now, Claude: Model(settings),
		Lists: &lists.Lists{Folder: settings.Lists, Client: &http.Client{Timeout: 2 * time.Minute}, Sources: lists.Sources},
	}
}

// Model is the connection to Claude through the broker. It has no limit for the time, because the payer has one for every request.
func Model(settings config.Settings) *claude.Client {
	return &claude.Client{URL: "http://broker" + broker.ClaudePath, HTTP: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", settings.Broker)
		}}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// Coordinator of an installation.
type Coordinator struct {
	settings     config.Settings
	store        *store.Store
	outside      Outside
	repositories rights.Repositories
	intake       *intake.Intake
	worker       *worker.Worker
	publisher    *publish.Publisher
	desk         *desk.Desk
	languages    map[string]language // only the publisher uses it
}

type language struct {
	name  string
	until time.Time
}

// Database is where the coordinator keeps everything.
func Database(settings config.Settings) string {
	return filepath.Join(settings.Data, "coordinator.sqlite3")
}

// New coordinator.
func New(settings config.Settings, s *store.Store, outside Outside) *Coordinator {
	settings.Checkers = Checkers(settings)
	c := &Coordinator{settings: settings, store: s, outside: outside, repositories: rights.NewRepositories(settings, s), languages: map[string]language{}}
	c.intake = intake.New(settings, outside.Platform, s, outside.Now)
	c.worker = &worker.Worker{Settings: settings, Platform: outside.Platform, Store: s, Claude: outside.Claude, Mirror: mirror.New(settings.Mirrors),
		Lists: outside.Lists, Now: outside.Now}
	c.publisher = &publish.Publisher{Settings: settings, Platform: outside.Platform, Store: s, Repositories: c.repositories, Now: outside.Now, Language: c.language}
	c.desk = desk.New(settings, outside.Platform, outside.Keys, s, outside.Now)
	return c
}

// language of a repository now. The checks ask for it again and again.
func (c *Coordinator) language(ctx context.Context, name string) string {
	known := c.languages[name]
	if now := c.outside.Now(); !now.Before(known.until) {
		known = language{c.worker.Language(ctx, name), now.Add(languageAge)}
		c.languages[name] = known
	}
	return known.name
}

// Alone makes sure that no other coordinator works with the same data. The lock ends with the process.
func Alone(settings config.Settings) (*os.File, error) {
	file, err := os.OpenFile(filepath.Join(settings.Data, "coordinator.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, errors.Join(errors.New("another coordinator works with the same data"), file.Close())
	}
	return file, nil
}

// Checkers is the socket of the container with the static analysers.
func Checkers(settings config.Settings) string {
	return cmp.Or(settings.Checkers, "/run/clawdigger/checkers.sock")
}

// Engines are the sockets of the containers for reviews that the settings want.
//
// @relation(REV-905, scope=function)
func Engines(settings config.Settings) []string {
	sockets := make([]string, settings.ReviewsAtOnce)
	for i := range sockets {
		sockets[i] = filepath.Join(settings.Engines, strconv.Itoa(i+1), "checkers.sock")
	}
	return sockets
}

// Run until the context ends, or until a part cannot work at all. Call Alone before.
func (c *Coordinator) Run(ctx context.Context) error {
	if err := c.takeOver(ctx); err != nil || ctx.Err() != nil {
		return err
	}
	if count, err := c.store.Interrupted(ctx, c.outside.Now()); err != nil {
		return err
	} else if count > 0 {
		slog.Info("interrupted reviews go on", "count", count)
	}
	within, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var all sync.WaitGroup
	defer all.Wait()
	defer stop(nil) // first, so that the others notice
	// Each side has a socket of its own, with only what it needs.
	for side, handler := range map[string]http.Handler{"web": c.desk.Web(), "api": c.desk.API(), "broker": c.desk.Broker()} {
		listener, err := run.ListenPrivate(filepath.Join(c.settings.Desk, side, "desk.sock"))
		if err != nil {
			return fmt.Errorf("the socket for %s: %w", side, err)
		}
		all.Go(func() {
			// Anything that a request can need, such as an answer of the platform.
			server := &http.Server{Handler: handler, ReadTimeout: 30 * time.Second, WriteTimeout: 5 * time.Minute}
			if err := run.Serve(within, listener, server); err != nil {
				stop(fmt.Errorf("the socket for %s: %w", side, err))
			}
		})
	}
	c.tell(ctx)
	for name, work := range map[string]func(context.Context){
		"intake": c.intake.Run, "publisher": c.publish, "search": c.search,
		"worker": func(ctx context.Context) { c.worker.Run(ctx, Engines(c.settings)) },
	} {
		all.Go(func() { keep(within, name, work) })
	}
	<-within.Done()
	if ctx.Err() != nil { // the container is stopped
		return nil
	}
	return context.Cause(within)
}

// takeOver what the earlier service in Python has left behind. That needs the numbers of the repositories, so nothing else begins
// before the platform has given them.
func (c *Coordinator) takeOver(ctx context.Context) error {
	path := filepath.Join(c.settings.Data, "clawdigger.sqlite3")
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if done, err := c.store.HasTakenOver(ctx); err != nil || done {
		return err
	}
	for {
		err := c.desk.Search(ctx)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return nil //nolint:nilerr // the container is stopped
		}
		slog.Warn("the reviews of the earlier version are not taken over yet, because GitHub does not say which repositories there are", "error", err)
		rest(ctx, again)
	}
	taken, err := c.store.TakeOver(ctx, path, c.settings.Control, c.settings.URL, c.outside.Now())
	if err != nil {
		return err
	}
	slog.Info("reviews and costs of the earlier version are taken over. Access tokens have to be created again", "jobs", taken.Jobs, "dollars", fmt.Sprintf("%.2f", taken.Dollars))
	if len(taken.Gone) > 0 {
		slog.Warn("the GitHub App does not reach these repositories any more, so their reviews are left out", "repositories", strings.Join(taken.Gone, " "))
	}
	return nil
}

func (c *Coordinator) tell(ctx context.Context) {
	active, err := c.repositories.Active(ctx)
	if err != nil {
		slog.Error("the repositories are not readable", "error", err)
		return
	}
	writes := slices.DeleteFunc(slices.Clone(active), func(name string) bool {
		publishes, err := c.repositories.Publishes(ctx, name)
		return !publishes || err != nil
	})
	slog.Info("the coordinator works", "version", version.Number, "repositories", len(active), "writes into", strings.Join(writes, " "), "reviews at once", c.settings.ReviewsAtOnce)
}

// keep a part working. A bug in one of them does not end the others.
func keep(ctx context.Context, name string, work func(context.Context)) {
	for ctx.Err() == nil {
		if err := run.Safely(name, func() error { work(ctx); return nil }); err != nil {
			rest(ctx, again)
		}
	}
}

func rest(ctx context.Context, pause time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(pause):
	}
}

// search for the repositories in which the GitHub App is installed.
//
// @relation(REV-085, scope=function)
func (c *Coordinator) search(ctx context.Context) {
	for ctx.Err() == nil {
		if err := c.desk.Search(ctx); err != nil && ctx.Err() == nil {
			slog.Error("the repositories of the GitHub App are not known", "error", err)
		}
		rest(ctx, searchPoll)
	}
}

// publish results, and keep the entries among the checks up to date.
func (c *Coordinator) publish(ctx context.Context) {
	for ctx.Err() == nil {
		worked, err := c.publisher.Next(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Error("the results are not readable", "error", err)
		}
		if worked && err == nil {
			continue // the checks come after the results that they name
		}
		if err := c.showChecks(ctx); err != nil && ctx.Err() == nil {
			slog.Error("the checks are not up to date", "error", err)
		}
		rest(ctx, publishPoll)
	}
}

// showChecks also of repositories that somebody has just deactivated, or they would say for ever that a review waits.
//
// @relation(REV-044, REV-128, scope=function)
func (c *Coordinator) showChecks(ctx context.Context) error {
	var problems []error
	show := func(name string, id int64, ends bool) {
		if err := c.publisher.ShowChecks(ctx, name, id, ends); err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", name, err))
		}
	}
	active, err := c.repositories.Active(ctx)
	if err != nil {
		return err
	}
	for _, name := range active {
		publishes, err := c.repositories.Publishes(ctx, name)
		if err != nil {
			return err
		}
		id, err := c.store.Repository(ctx, c.settings.URL, name)
		if errors.Is(err, store.ErrUnknown) { // nobody has looked there yet
			continue
		} else if err != nil {
			return err
		}
		if !publishes { // a person can have chosen that while an entry still said that a review runs
			if open, err := c.store.HasOpenChecks(ctx, id); err != nil {
				return err
			} else if !open {
				continue
			}
		}
		show(name, id, !publishes)
	}
	ending, err := c.repositories.Ending(ctx)
	if err != nil {
		return err
	}
	for _, one := range ending {
		show(one.Name, one.ID, true)
	}
	return errors.Join(problems...)
}

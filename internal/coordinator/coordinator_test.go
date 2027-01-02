package coordinator

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/github"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
)

// The whole program is tested in cmd/clawdigger-coordinator.

// @relation(REV-905, scope=function)
func TestEveryReviewHasItsContainer(t *testing.T) {
	got := Engines(config.Settings{Engines: "/e", ReviewsAtOnce: 3})
	if want := []string{"/e/1/checkers.sock", "/e/2/checkers.sock", "/e/3/checkers.sock"}; !reflect.DeepEqual(got, want) {
		t.Error(got)
	}
}

func TestOnlyOneCoordinator(t *testing.T) {
	settings := config.Settings{Data: t.TempDir()}
	lock, err := Alone(settings)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Alone(settings); err == nil || !strings.Contains(err.Error(), "another coordinator") {
		t.Error(err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := Alone(settings)
	if err != nil {
		t.Fatal("the lock stays after the end", err)
	}
	_ = again.Close()
	if _, err := Alone(config.Settings{Data: filepath.Join(settings.Data, "none")}); err == nil {
		t.Error("no folder")
	}
}

func TestBugEndsOnlyOnePart(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer stop()
	var other atomic.Int64
	done := make(chan bool)
	go func() {
		keep(ctx, "other", func(context.Context) { other.Add(1); time.Sleep(time.Millisecond) })
		close(done)
	}()
	calls := 0
	keep(ctx, "bad", func(context.Context) { calls++; panic("x") })
	<-done
	if calls != 1 || other.Load() < 10 { // it rests after a bug
		t.Error(calls, other.Load())
	}
}

// hub only knows entries among the checks.
type hub struct {
	Platform
	status string
	fail   error
	shown  int
	heads  []string // commits with an entry
}

func (h *hub) OwnName(context.Context) (string, error) { return "digger[bot]", nil }

func (h *hub) File(context.Context, string, string) (string, bool, error) { return "", false, nil }

func (h *hub) ShowCheck(_ context.Context, _, head string, _, _ int64, _ string, check platform.Check) (int64, error) {
	h.shown++
	h.heads = append(h.heads, head)
	if h.fail == nil {
		h.status = check.Status
	}
	return 1, h.fail
}

// @relation(REV-044, REV-128, scope=function)
func TestChecksEndWithTheRepository(t *testing.T) {
	for name, refused := range map[string]bool{"taken": false, "refused": true} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			s, err := store.Open(ctx, filepath.Join(t.TempDir(), "x.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			now, at := time.Now(), &hub{}
			settings := config.Settings{URL: "https://github.com", Limits: config.Limits{MonthStartsOn: 1}, Review: config.Review{Language: "English"}}
			c := New(settings, s, Outside{Platform: at, Now: func() time.Time { return now }})
			if err := s.KeepInstalled(ctx, settings.URL, []platform.Installed{{Number: 7, Name: "a/b"}}, now); err != nil {
				t.Fatal(err)
			}
			if err := s.Activate(ctx, 1, store.Publish); err != nil {
				t.Fatal(err)
			}
			if _, _, err := s.Add(ctx, store.Order{Repository: 1, Number: 5, Head: "h", Ready: now.Add(time.Hour)}, now); err != nil {
				t.Fatal(err)
			}
			if err := c.showChecks(ctx); err != nil || at.status != "queued" {
				t.Fatal(at.status, err)
			}
			if err := s.Deactivate(ctx, 1, now); err != nil {
				t.Fatal(err)
			}
			if busy, err := s.IsBusy(ctx, 1); !busy || err != nil {
				t.Error("the service loses its access before it can say so", err)
			}
			if refused {
				at.fail = &github.Error{Status: 403}
			}
			if err := c.showChecks(ctx); err != nil || (at.status == "completed") == refused {
				t.Error(at.status, err)
			}
			if busy, err := s.IsBusy(ctx, 1); busy || err != nil {
				t.Error("the access never ends", err)
			}
			shown := at.shown
			if err := c.showChecks(ctx); err != nil || at.shown != shown {
				t.Error("again and again", at.shown-shown, err)
			}
		})
	}
}

// keyring knows the repositories of the GitHub App.
type keyring struct {
	found          []platform.Installed
	failed, others []string
}

func (k keyring) Repositories(context.Context) (platform.Listing, error) {
	return platform.Listing{Found: k.found, Failed: k.failed, Others: k.others}, nil
}

// @relation(REV-903, scope=function)
func TestEarlierVersionIsTakenOver(t *testing.T) {
	ctx, folder := t.Context(), t.TempDir()
	dump, err := os.ReadFile("../store/testdata/former.sql")
	if err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite", filepath.Join(folder, "clawdigger.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.ExecContext(ctx, string(dump)); err != nil {
		t.Fatal(err)
	}
	settings := config.Settings{URL: "https://github.com", Data: folder, Control: filepath.Join(folder, "none")}
	s, err := store.Open(ctx, Database(settings))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c := New(settings, s, Outside{Platform: &hub{}, Keys: keyring{found: []platform.Installed{{Number: 7, Name: "a/b"}}}, Now: time.Now})
	for range 2 { // the second time, nothing happens
		if err := c.takeOver(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if title, text, err := s.Text(ctx, 4); err != nil || title == "" || text != "text ä" {
		t.Error(title, text, err)
	}
	// Somebody removes what nobody needs any more.
	if err := errors.Join(old.Close(), os.Remove(filepath.Join(folder, "clawdigger.sqlite3")), c.takeOver(ctx)); err != nil {
		t.Error(err)
	}
}

// A person can choose that the service only shows its results, while an entry still says that a review waits.
//
// @relation(REV-044, REV-128, scope=function)
func TestChecksEndInAQuietRepository(t *testing.T) {
	for name, isActive := range map[string]bool{"active": true, "deactivated again": false} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			s, err := store.Open(ctx, filepath.Join(t.TempDir(), "x.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			now, at := time.Now(), &hub{}
			settings := config.Settings{URL: "https://github.com", Limits: config.Limits{MonthStartsOn: 1}, Review: config.Review{Language: "English"}}
			c := New(settings, s, Outside{Platform: at, Now: func() time.Time { return now }})
			step := func(problems ...error) {
				t.Helper()
				if err := errors.Join(problems...); err != nil {
					t.Fatal(err)
				}
			}
			step(s.KeepInstalled(ctx, settings.URL, []platform.Installed{{Number: 7, Name: "a/b"}}, now), s.Activate(ctx, 1, store.Publish))
			_, _, err = s.Add(ctx, store.Order{Repository: 1, Number: 5, Head: "h", Ready: now.Add(time.Hour)}, now)
			step(err, c.showChecks(ctx), s.Deactivate(ctx, 1, now), s.Activate(ctx, 1, store.Quiet))
			if at.status != "queued" {
				t.Fatal(at.status)
			}
			// What runs by now must not appear there.
			_, _, err = s.Add(ctx, store.Order{Repository: 1, Number: 6, Head: "new", Ready: now}, now)
			if step(err); !isActive {
				if _, err := s.Claim(ctx, now, time.Hour); err != nil {
					t.Fatal(err)
				}
				step(s.Deactivate(ctx, 1, now))
			}
			at.heads = nil
			step(c.showChecks(ctx))
			if !reflect.DeepEqual(at.heads, []string{"h"}) {
				t.Error("there are entries for", at.heads)
			}
			if open, err := s.HasOpenChecks(ctx, 1); at.status != "completed" || open || err != nil {
				t.Error(at.status, open, err)
			}
			shown := at.shown
			if step(c.showChecks(ctx)); at.shown != shown {
				t.Error("again and again")
			}
		})
	}
}

// growing is a keyring that has one more repository at every look.
type growing struct{ looks atomic.Int64 }

func (g *growing) Repositories(context.Context) (platform.Listing, error) {
	found := []platform.Installed{}
	for number := range g.looks.Add(1) {
		found = append(found, platform.Installed{Number: number + 1, Name: fmt.Sprintf("a/r%d", number+1)})
	}
	return platform.Listing{Found: found}, nil
}

// The list is asked for at the start and then again and again, without anybody who looks at the web page.
//
// @relation(REV-085, scope=function)
func TestNewRepositoriesAreFound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "x.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		keys := &growing{}
		settings := config.Settings{URL: "https://github.com", Limits: config.Limits{MonthStartsOn: 1}}
		c := New(settings, s, Outside{Platform: &hub{}, Keys: keys, Now: time.Now})
		ctx, stop := context.WithCancel(t.Context())
		ended := make(chan struct{})
		go func() { c.search(ctx); close(ended) }()
		for look := 1; look <= 3; look++ {
			time.Sleep(time.Second)
			synctest.Wait()
			all, err := s.AllKnown(t.Context(), settings.URL)
			if err != nil || len(all) != look || keys.looks.Load() != int64(look) {
				t.Error(look, keys.looks.Load(), all, err)
			}
			for _, one := range all {
				if one.IsActive() {
					t.Error("something happens in", one.Name)
				}
			}
			time.Sleep(searchPoll - time.Second)
		}
		stop()
		<-ended
	})
}

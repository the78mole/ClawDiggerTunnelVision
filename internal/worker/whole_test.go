package worker

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/engine"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/model"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/rights"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
)

// steps plays the engine for a whole repository with so many parts of 100 lines.
func (w *world) steps(parts int) func(map[string]any, func(string) string) string {
	return func(job map[string]any, say func(string) string) string {
		switch job["whole"] {
		case "": // a pull request
			say(plan)
			return `{"result":{"skip":"x"}}`
		case "split":
			var found []string
			for i := range parts {
				found = append(found, fmt.Sprintf(`{"lines":100,"files":["%d.py"]}`, i+1))
			}
			return `{"result":{"parts":[` + strings.Join(found, ",") + `],"left_out":["large"]}}`
		case "part":
			say(plan)
			file := job["files"].([]any)[0].(string)
			for _, text := range []string{"one ", "two "} {
				if answer := say(request(w, job, text+file)); !strings.HasPrefix(answer, `{"answer":`) {
					return `{"failed":"ProviderError: no answer"}`
				}
			}
			return fmt.Sprintf(`{"result":{"review":{"findings":[{"path":%q}]},"text":"","lines":100,"findings":1}}`, file)
		case "combine":
			say(plan)
			about, _ := json.Marshal(job["about"])
			return fmt.Sprintf(`{"result":{"review":{"findings":[],"about":%s},"text":"%d parts","lines":5,"findings":0}}`, about, len(job["done"].([]any)))
		}
		w.Error("another step", job["whole"])
		return ""
	}
}

// whole orders a review, counts the files and starts it.
func (w *world) whole(how store.Start) int64 {
	w.Helper()
	id, _, err := w.Store.See(w.Context(), "https://github.com", number, "a/b", w.now)
	if err != nil {
		w.Fatal(err)
	}
	job, err := w.Store.Estimate(w.Context(), store.Order{Repository: id, Head: w.git("rev-parse", "main")}, w.now)
	if err != nil {
		w.Fatal(err)
	}
	w.next()
	if how.At.IsZero() {
		how.At = w.now
	}
	if err := w.Store.StartWhole(w.Context(), job, how, model.InBatch, w.now); err != nil {
		w.Fatal(err)
	}
	return job
}

// now says how the parts stand, such as "done open", and how the job does.
func (w *world) stands(want, state, reason string) {
	w.Helper()
	id, _ := w.Store.Repository(w.Context(), "https://github.com", "a/b")
	found, err := w.Store.Latest(w.Context(), id, 0)
	if err != nil || found == nil {
		w.Fatal(found, err)
	}
	parts, err := w.Store.Parts(w.Context(), found.ID)
	if err != nil {
		w.Fatal(err)
	}
	var got []string
	for _, one := range parts {
		got = append(got, one.State)
	}
	if strings.Join(got, " ") != want || found.State != state || !strings.Contains(found.Reason, reason) {
		w.Errorf("%v, %s: %q instead of %s, %s: %s", got, found.State, found.Reason, want, state, reason)
	}
}

func answers(count int) (all []string) {
	for i := range count {
		all = append(all, fmt.Sprintf(`{"n":%d}`, i))
	}
	return all
}

func TestWholeRepository(t *testing.T) {
	w := begin(t, "")
	w.script, w.answers = w.steps(2), answers(4)
	job := w.whole(store.Start{})
	w.add(nil) // a pull request comes in between
	w.stands("open open", "waiting", "")
	for _, want := range []string{"open open", "done open", "done done"} {
		w.next()
		w.stands(want, "waiting", "")
	}
	w.next()
	w.stands("done done", "done", "")
	if w.tasks[1]["whole"] != "" || len(w.tasks) != 5 {
		t.Errorf("the pull request had to wait: %v", w.tasks)
	}
	last := w.tasks[4]
	if want := map[string]any{"parts": map[string]any{"done": 2.0, "total": 2.0}, "left_out": []any{"large"}, "ended": ""}; !reflect.DeepEqual(last["about"], want) {
		t.Errorf("%v", last["about"])
	}
	if done := last["done"].([]any); len(done) != 2 || !reflect.DeepEqual(done[0], map[string]any{"findings": []any{map[string]any{"path": "1.py"}}}) {
		t.Errorf("%v", done)
	}
	if w.tasks[2]["marker"] == "" || w.tasks[2]["marker"] != w.tasks[3]["marker"] {
		t.Error("every part has a marker of its own")
	}
	if post := w.post(); post == nil || post.Job != job || post.Number != 0 {
		t.Errorf("%+v", post)
	}
	if sizes, err := w.Store.PartSizes(t.Context(), w.Settings.Review.Model); err != nil || len(sizes) != 2 || sizes[0].Cost != 2*10_000 {
		t.Error(sizes, err)
	}
}

func TestPartFails(t *testing.T) {
	w := begin(t, "")
	w.script, w.answers = w.steps(3), answers(3) // the model is busy in the middle of the second part
	w.whole(store.Start{})
	w.next()
	w.next()
	w.stands("done begun open", "waiting", "busy")
	w.next()
	w.stands("done begun open", "waiting", "busy") // it waits for the next attempt
	for _, pause := range retries {
		w.now = w.now.Add(pause)
		w.next()
	}
	w.stands("done left left", "waiting", "busy")
	w.next()
	w.stands("done left left", "done", "")
	if about := w.tasks[len(w.tasks)-1]["about"].(map[string]any); !strings.Contains(about["ended"].(string), "busy") {
		t.Error(about)
	}
	// Without any finished part, there is no result.
	w = begin(t, "")
	w.script = w.steps(1)
	w.whole(store.Start{})
	w.next()
	w.stands("open", "waiting", "busy")
	for _, pause := range retries {
		w.now = w.now.Add(pause)
		w.next()
	}
	w.next()
	w.stands("left", "failed", "busy")
}

// @relation(REV-049, scope=function)
func TestReasonsAgainstAPart(t *testing.T) {
	for name, one := range map[string]struct {
		change                      func(*world)
		first, state, reason, later string // later: with a finished part
	}{
		"paused": {func(w *world) {
			id, _ := w.Store.Repository(w.Context(), "https://github.com", "a/b")
			_ = w.Store.Pause(w.Context(), id, w.now)
		}, "open open", "waiting", store.Paused, "done open"},
		"limit":            {func(w *world) { w.Settings.Limits.FiveHours = 1000 }, "open open", "refused", "are needed", "done left"},
		"wait":             {func(w *world) { w.Settings.Limits.FiveHours = 600_000 }, "begun open", "waiting", "", "done open"},
		"not active":       {func(w *world) { w.Settings.Repositories = nil }, "open open", "skipped", store.Inactive, "done left"},
		"other repository": {func(w *world) { w.pull.RepositoryNumber = 1 }, "open open", "waiting", "another repository", "done open"},
		"no sandbox":       {func(w *world) { w.engine += "x" }, "open open", "waiting", "does not answer", "done open"},
	} {
		t.Run(name, func(t *testing.T) {
			if name != "wait" {
				w := begin(t, "")
				w.script = w.steps(2)
				w.whole(store.Start{})
				w.answers = answers(2)
				one.change(w)
				w.next()
				w.stands(one.first, one.state, one.reason)
			}
			w := begin(t, "")
			w.script = w.steps(2)
			w.whole(store.Start{})
			w.answers = answers(4)
			w.next()
			if name == "wait" { // somebody else has used the limit
				if err := w.Store.Spend(t.Context(), store.Lease{Job: 1}, store.Used{Model: "m"}, 500_000, w.now); err != nil {
					t.Fatal(err)
				}
			}
			one.change(w)
			w.next()
			w.stands(one.later, "waiting", one.reason)
		})
	}
}

// @relation(REV-073, REV-127, scope=function)
func TestPartsWaitSideBySide(t *testing.T) {
	w := begin(t, "")
	w.script, w.ended = w.steps(sideBySide+1), map[string]bool{}
	w.whole(store.Start{Batch: true})
	for range sideBySide {
		w.next()
	}
	w.stands(strings.Repeat("begun ", sideBySide)+"open", "waiting", "batch")
	engines := len(w.tasks)
	w.next()
	w.stands(strings.Repeat("begun ", sideBySide)+"open", "waiting", "the answers come in batches")
	w.now = w.now.Add(time.Minute)
	w.next()
	if len(w.tasks) != engines || w.batches != sideBySide {
		t.Error("the engine runs although no batch has ended", len(w.tasks)-engines, w.batches)
	}
	w.ended["b2"] = true
	w.now = w.now.Add(time.Minute)
	w.next() // the second request of the second part
	if w.batches != sideBySide+1 || len(w.tasks) != engines+1 {
		t.Error(w.batches, len(w.tasks))
	}
	w.ended["b9"] = true
	w.now = w.now.Add(time.Minute)
	w.next()
	w.stands("begun done "+strings.Repeat("begun ", sideBySide-2)+"open", "waiting", "")
	w.next() // so the last one can begin
	w.stands("begun done "+strings.Repeat("begun ", sideBySide-1)[:6*(sideBySide-1)-1], "waiting", "")
	if len(w.asked) != 0 {
		t.Error("a request without a batch")
	}
	if sizes, err := w.Store.PartSizes(t.Context(), w.Settings.Review.Model); err != nil || len(sizes) != 1 || sizes[0].Cost != 2*10_000 {
		t.Error("the price without batches", sizes, err)
	}
}

// @relation(REV-075, scope=function)
func TestFinishedInTime(t *testing.T) {
	w := begin(t, "")
	w.script, w.ended = w.steps(2), map[string]bool{}
	w.whole(store.Start{Batch: true, FinishBy: w.now.Add(time.Hour)})
	w.next()
	w.next()
	w.stands("begun begun", "waiting", "batch")
	w.now, w.answers = w.now.Add(41*time.Minute), answers(4)
	w.next()
	w.stands("done begun", "waiting", "")
	if len(w.asked) != 2 {
		t.Error("it still waits for the batch", len(w.asked))
	}
	w.now = w.now.Add(time.Minute) // one part needs 10 minutes, and there are 18
	w.next()
	w.stands("done begun", "waiting", "the answers come in batches")
	w.now = w.now.Add(10 * time.Minute)
	w.Settings.Limits.FiveHours = 500_000 // not enough for the full price
	w.next()
	w.stands("done begun", "waiting", "the answers come in batches")
	w.Settings.Limits.FiveHours = 20 * store.Dollar
	w.now = w.now.Add(time.Minute)
	w.next()
	w.stands("done done", "waiting", "")
}

// @relation(REV-100, scope=function)
func TestTokenPaysEveryPart(t *testing.T) {
	w := begin(t, signIn)
	w.script, w.answers = w.steps(2), answers(4)
	token := store.Token{ID: "t1", Name: "x", Creator: "mole", Created: w.now, Until: w.now.Add(time.Hour),
		Rights: store.Rights{API: "write", MCP: "none", Everywhere: true, Budget: 2 * store.Dollar}}
	if err := w.Store.AddToken(t.Context(), token, [32]byte{1}); err != nil {
		t.Fatal(err)
	}
	budget := rights.Budget(token, 1)
	w.whole(store.Start{Payer: "t1", Way: "api", Budget: &budget})
	w.next()
	w.stands("done open", "waiting", "")
	if err := w.Store.RevokeToken(t.Context(), "t1"); err != nil {
		t.Fatal(err)
	}
	w.next()
	w.stands("done left", "waiting", "does not hold any more")
	w.next()
	w.stands("done left", "done", "")
}

// @relation(REV-076, scope=function)
func TestStopAtOnceWhileTheModelAnswers(t *testing.T) {
	w := begin(t, "")
	inner := w.steps(2)
	w.script = inner
	job := w.whole(store.Start{})
	w.answers = answers(1)
	w.script = func(job1 map[string]any, say func(string) string) string {
		if err := w.Store.StopWhole(w.Context(), job, true, w.now); err != nil {
			t.Error(err)
		}
		return inner(job1, say)
	}
	w.next()
	w.stands("left left", "waiting", "")
	if len(w.asked) != 0 {
		t.Error("it still asks the model")
	}
	w.next()
	w.stands("left left", "skipped", store.Aborted)
	if _, err := w.Store.ContinueWhole(t.Context(), 1, nil, w.now); !errors.Is(err, store.ErrUnknown) {
		t.Error(err)
	}
}

// @relation(REV-076, scope=function)
func TestStopAtOnceTakesBackTheBatches(t *testing.T) {
	for name, atOnce := range map[string]bool{"at once": true, "in time": false} {
		t.Run(name, func(t *testing.T) {
			w := begin(t, "")
			w.T, w.script, w.ended = t, w.steps(3), map[string]bool{}
			job := w.whole(store.Start{Batch: true})
			w.next()
			w.next()
			w.stands("begun begun open", "waiting", "batch")
			if err := w.Store.StopWhole(t.Context(), job, atOnce, w.now); err != nil {
				t.Fatal(err)
			}
			if err := engine.Settle(t.Context(), w.Store, w, w.now); err != nil {
				t.Fatal(err)
			}
			if !atOnce { // what has begun is finished
				w.stands("begun begun left", "waiting", "")
				if len(w.gone) != 0 {
					t.Error("taken back:", w.gone)
				}
				return
			}
			if !reflect.DeepEqual(w.gone, []string{"b1", "b2"}) {
				t.Error("taken back:", w.gone)
			}
			w.next()
			w.stands("left left left", "skipped", store.Aborted)
			if w.batches != 2 || len(w.asked) != 0 {
				t.Error("it goes on", w.batches, len(w.asked))
			}
		})
	}
}

func TestNothingToCount(t *testing.T) {
	w := begin(t, "")
	w.script = w.steps(0)
	id, _, err := w.Store.See(t.Context(), "https://github.com", number, "a/b", w.now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Store.Estimate(t.Context(), store.Order{Repository: id, Head: w.git("rev-parse", "main"), Deep: true}, w.now); err != nil {
		t.Fatal(err)
	}
	w.next()
	w.stands("", "skipped", "only generated or ignored files")
}

// All parts are paid, but their results could not be combined. Then only that is done again.
//
// @relation(REV-103, scope=function)
func TestResultThatIsMissingIsMadeUpFor(t *testing.T) {
	w := begin(t, "")
	good := w.steps(1)
	w.script, w.answers = func(job map[string]any, say func(string) string) string {
		if job["whole"] == "combine" {
			return `{"failed":"SnapshotError: x"}`
		}
		return good(job, say)
	}, answers(2)
	w.whole(store.Start{})
	w.next()
	for _, pause := range retries {
		w.next()
		w.now = w.now.Add(pause)
	}
	w.next()
	w.stands("done", "failed", "SnapshotError")
	w.script = good
	next, err := w.Store.ContinueWhole(t.Context(), 1, func(string, int) (store.Money, error) { return 1, nil }, w.now)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Store.StartWhole(t.Context(), next, store.Start{At: w.now}, model.InBatch, w.now); err != nil {
		t.Fatal(err)
	}
	w.next()
	w.stands("", "done", "")
	if len(w.asked) != 2 || len(w.tasks[len(w.tasks)-1]["done"].([]any)) != 1 {
		t.Error("a part is paid twice", len(w.asked))
	}
}

// A budget that only waits for the end of other parts is no reason to leave the rest.
//
// @relation(REV-100, scope=function)
func TestShortBudgetWaitsForTheOtherParts(t *testing.T) {
	w := begin(t, signIn)
	w.script, w.ended = w.steps(2), map[string]bool{}
	token := store.Token{ID: "t1", Name: "x", Creator: "mole", Created: w.now, Until: w.now.Add(48 * time.Hour),
		Rights: store.Rights{API: "write", MCP: "none", Everywhere: true, Budget: store.Dollar * 6 / 10}}
	if err := w.Store.AddToken(t.Context(), token, [32]byte{1}); err != nil {
		t.Fatal(err)
	}
	budget := rights.Budget(token, 1)
	w.whole(store.Start{Batch: true, Payer: "t1", Way: "api", Budget: &budget, FinishBy: w.now.Add(2*partTime + 30*time.Second)})
	w.next()
	w.stands("begun open", "waiting", "batch")
	w.now, w.answers = w.now.Add(30*time.Second), answers(4) // now the second part needs the full price
	w.next()
	w.stands("begun open", "waiting", "")
	for range 6 {
		w.now = w.now.Add(time.Minute)
		if _, err := w.Next(t.Context(), w.engine); err != nil {
			t.Fatal(err)
		}
	}
	w.stands("done begun", "waiting", "") // there is enough time for a batch again
}

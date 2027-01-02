package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func half(whole Money) Money { return whole / 2 }

func dollars(amount float64) Money { return Money(amount * float64(Dollar)) }

// offer a review of a repository with parts that cost so many dollars.
func offer(t *testing.T, s *Store, repository int64, parts ...float64) int64 {
	t.Helper()
	job := must[int64](t)(s.Estimate(ctx, Order{Repository: repository, Head: "w", Title: "Whole"}, start))
	held := claim(t, s, start)
	if held == nil || held.Job != job || held.Number != 0 {
		t.Fatal(held)
	}
	var all []Part
	for i, one := range parts {
		all = append(all, Part{Lines: 100 * (i + 1), Files: []string{fmt.Sprintf("%d.py", i+1)}, Estimate: dollars(one)})
	}
	if err := s.Offer(ctx, held.Lease, "m", all, []string{"large"}); err != nil {
		t.Fatal(err)
	}
	return job
}

// states of the parts, such as "done begun open".
func states(t *testing.T, s *Store, job int64) string {
	t.Helper()
	var found []string
	for _, one := range must[[]Part](t)(s.Parts(ctx, job)) {
		found = append(found, one.State)
	}
	return strings.Join(found, " ")
}

func (s *Store) reserved(t *testing.T, job int64) (found Money) {
	t.Helper()
	if err := s.db.QueryRow("SELECT "+restOfJob+" FROM jobs WHERE id = ?", job).Scan(&found); err != nil {
		t.Fatal(err)
	}
	return found
}

func TestWholeRepositoryInParts(t *testing.T) {
	s, _ := filled(t)
	job := offer(t, s, 1, 1, 2, 3)
	if state(t, s, job) != "offered" || claim(t, s, start.Add(time.Hour)) != nil {
		t.Fatal("it begins before somebody has confirmed the price")
	}
	if found := must[Offered](t)(s.WholeJob(ctx, job)); found != (Offered{1, "offered", 6 * Dollar}) {
		t.Errorf("%+v", found)
	}
	if err := s.StartWhole(ctx, job, Start{At: start.Add(time.Hour)}, half, start); err != nil {
		t.Fatal(err)
	}
	if err := s.StartWhole(ctx, job, Start{At: start}, half, start); !errors.Is(err, ErrUnknown) {
		t.Error("started twice", err)
	}
	if claim(t, s, start) != nil {
		t.Error("too early")
	}
	now := start.Add(time.Hour)
	for part := 1; part <= 3; part++ {
		held := claim(t, s, now)
		if verdict := must[Verdict](t)(s.BeginPart(ctx, held.Lease, part, dollars(float64(part)), plain, now)); !verdict.Start {
			t.Fatal(part, verdict)
		}
		if got := s.reserved(t, job); got != dollars(float64(part)) {
			t.Error("only what has begun is reserved", part, got)
		}
		at := Place{Part: AnswersOf(part), Step: 0}
		if err := errors.Join(s.Paid(ctx, held.Lease, "", Used{Model: "m"}, dollars(0.5), at, []byte("{}"), now), s.Keep(ctx, held.Lease, Kept{Model: "m", Marker: "x"}),
			s.KeepPart(ctx, held.Lease, part, []byte(fmt.Sprintf(`{"n":%d}`, part)), dollars(0.75))); err != nil {
			t.Fatal(err)
		}
		if got := s.reserved(t, job); got != 0 {
			t.Error("a finished part still reserves", got)
		}
		if _, err := s.Answer(ctx, job, at.Part, 0); !errors.Is(err, ErrUnknown) {
			t.Error("answers of a finished part stay", err)
		}
		if err := s.Postpone(ctx, held.Lease, now, ""); err != nil {
			t.Fatal(err)
		}
	}
	found := must[*Whole](t)(s.Whole(ctx, job))
	if want := (&Whole{LeftOut: []string{"large"}, Done: 3, Total: 3}); !reflect.DeepEqual(found, want) {
		t.Errorf("%+v", found)
	}
	if done := must[[]json.RawMessage](t)(s.DoneParts(ctx, job)); len(done) != 3 || string(done[0]) != `{"n":1}` || string(done[2]) != `{"n":3}` {
		t.Errorf("%s", done)
	}
	if sizes := must[[]Size](t)(s.PartSizes(ctx, "m")); !reflect.DeepEqual(sizes, []Size{{300, dollars(0.75)}, {200, dollars(0.75)}, {100, dollars(0.75)}}) {
		t.Errorf("%+v", sizes)
	}
	if _, err := s.Whole(ctx, 99); !errors.Is(err, ErrUnknown) {
		t.Error(err)
	}
}

func TestOnlyOneReviewOfAWholeRepository(t *testing.T) {
	s, _ := filled(t)
	first := must[int64](t)(s.Estimate(ctx, Order{Repository: 1, Head: "w"}, start))
	second := offer(t, s, 1, 1) // nobody counts for the first one any more
	third := offer(t, s, 1, 1)
	if state(t, s, first) != "skipped" || state(t, s, second) != "skipped" || state(t, s, third) != "offered" {
		t.Error(state(t, s, first), state(t, s, second), state(t, s, third))
	}
	offer(t, s, 2, 1) // another repository
	if err := s.StartWhole(ctx, third, Start{At: start}, half, start); err != nil {
		t.Fatal(err)
	}
	for range 2 { // it waits, and then it runs
		if _, err := s.Estimate(ctx, Order{Repository: 1, Head: "w"}, start); !errors.Is(err, ErrBusy) {
			t.Error(err)
		}
		if _, err := s.ContinueWhole(ctx, 1, nil, start); !errors.Is(err, ErrBusy) {
			t.Error(err)
		}
		claim(t, s, start)
	}
	if _, err := s.Estimate(ctx, Order{Repository: 1, Number: 5, Head: "w"}, start); err == nil {
		t.Error("a pull request is no whole repository")
	}
	if _, _, err := s.Add(ctx, Order{Repository: 1, Head: "w"}, start); err == nil {
		t.Error("it waits without an estimate")
	}
}

func TestLimitsHoldBeforeEveryPart(t *testing.T) {
	s, _ := filled(t, 7)
	pull := claim(t, s, start)
	if verdict := must[Verdict](t)(s.Begin(ctx, pull.Lease, 2*Dollar, plain, start)); !verdict.Start {
		t.Fatal(verdict)
	}
	job := offer(t, s, 1, 3, 3, 9)
	if err := s.StartWhole(ctx, job, Start{At: start, Batch: true}, half, start); err != nil {
		t.Fatal(err)
	}
	held := claim(t, s, start)
	begin := func(part int, estimate float64) Verdict {
		t.Helper()
		return must[Verdict](t)(s.BeginPart(ctx, held.Lease, part, dollars(estimate), plain, start))
	}
	if !begin(1, 1.5).Start || !begin(2, 1.5).Start {
		t.Error("5 $ of 6 $ are needed")
	}
	if verdict := begin(3, 1.5); verdict.Start || verdict.Ready.IsZero() {
		t.Error("the parts of the same job and the pull request are left out", verdict)
	}
	if verdict := begin(3, 6.5); verdict.Start || !verdict.Ready.IsZero() {
		t.Error("this never fits", verdict)
	}
	if verdict := begin(1, 3); verdict.Start { // without batches it costs 1.50 $ more
		t.Error("the whole price does not fit", verdict)
	}
	if !begin(1, 2).Start || !begin(1, 1.5).Start || s.reserved(t, job) != dollars(3.5) {
		t.Error("only what comes on top is reserved", s.reserved(t, job))
	}
	if states(t, s, job) != "begun begun open" {
		t.Error(states(t, s, job))
	}
	// Without an answer, a part has not begun, and reserves nothing.
	if err := s.LaterPart(ctx, held.Lease, 1, start.Add(time.Minute), true); err != nil {
		t.Fatal(err)
	}
	if parts := must[[]Part](t)(s.Parts(ctx, job)); parts[0].State != PartOpen || parts[0].Attempts != 1 || !parts[0].Ready.Equal(start.Add(time.Minute)) || s.reserved(t, job) != dollars(1.5) {
		t.Errorf("%+v %s", parts[0], s.reserved(t, job))
	}
	if _, err := s.BeginPart(ctx, held.Lease, 4, 1, plain, start); !errors.Is(err, ErrUnknown) {
		t.Error(err)
	}
	if _, err := s.BeginPart(ctx, Lease{Job: job, number: 99}, 1, 1, plain, start); !errors.Is(err, ErrLeaseLost) {
		t.Error(err)
	}
	if _, err := s.BeginPart(ctx, held.Lease, 1, -1, plain, start); err == nil {
		t.Error("negative")
	}
}

// @relation(REV-100, scope=function)
func TestTokenPaysForAllParts(t *testing.T) {
	s, _ := filled(t)
	budget := &Budget{Name: "x", Limit: Limit{Amount: 5 * Dollar}, MonthStartsOn: 1, Payer: "t"}
	job := offer(t, s, 1, 3, 3)
	var over *OverBudget
	if err := s.StartWhole(ctx, job, Start{At: start, Payer: "t", Way: "api", Budget: budget}, half, start); !errors.As(err, &over) || over.Needed != 6*Dollar || over.Left != 5*Dollar {
		t.Error(err)
	}
	if state(t, s, job) != "offered" {
		t.Error("it starts all the same")
	}
	if err := s.StartWhole(ctx, job, Start{At: start, Batch: true, Payer: "t", Way: "api", Budget: budget}, half, start); err != nil {
		t.Fatal(err)
	}
	if rest := must[Money](t)(s.Left(ctx, *budget, start, 0)); rest != 2*Dollar {
		t.Error("the parts that are to come are forgotten", rest)
	}
	held := claim(t, s, start)
	if verdict := must[Verdict](t)(s.BeginPart(ctx, held.Lease, 1, dollars(1.5), plain, start)); !verdict.Start {
		t.Fatal(verdict)
	}
	if rest := must[Money](t)(s.Left(ctx, *budget, start, 0)); rest != 2*Dollar {
		t.Error("a part counts twice", rest)
	}
}

// begunWhole has one finished part, one that waits for its batch, and one that has not begun.
func begunWhole(t *testing.T, s *Store) *Job {
	t.Helper()
	job := offer(t, s, 1, 1, 1, 1)
	if err := s.StartWhole(ctx, job, Start{At: start, Batch: true}, half, start); err != nil {
		t.Fatal(err)
	}
	held := claim(t, s, start)
	for part := 1; part <= 2; part++ {
		must[Verdict](t)(s.BeginPart(ctx, held.Lease, part, dollars(0.5), plain, start))
	}
	if err := errors.Join(s.Keep(ctx, held.Lease, Kept{Model: "m", Marker: "x"}), s.KeepPart(ctx, held.Lease, 1, []byte(`{"n":1}`), 1),
		s.Ordered(ctx, held.Lease, Batch{ID: "b2", Job: job, Model: "m"}, dollars(0.1), Place{AnswersOf(2), 0}, []byte(`{"batch":"b2"}`))); err != nil {
		t.Fatal(err)
	}
	return held
}

// @relation(REV-120, scope=function)
func TestStopAWholeRepository(t *testing.T) {
	for _, one := range []struct {
		name            string
		atOnce, running bool
		want            string
		batches         int
	}{
		{"waiting", false, false, "done begun left", 0}, {"running", false, true, "done begun left", 0},
		{"waiting, at once", true, false, "done left left", 1}, {"running, at once", true, true, "done left left", 1},
	} {
		t.Run(one.name, func(t *testing.T) {
			s, _ := filled(t)
			held := begunWhole(t, s)
			if !one.running {
				if err := s.Postpone(ctx, held.Lease, start.Add(time.Hour), "x"); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.StopWhole(ctx, held.Job, one.atOnce, start); err != nil {
				t.Fatal(err)
			}
			if got := states(t, s, held.Job); got != one.want {
				t.Error(got)
			}
			if got := must[[]Batch](t)(s.Abandoned(ctx)); len(got) != one.batches {
				t.Error("batches that are taken back", got)
			}
			if err := s.Alive(ctx, held.Lease, start, time.Minute); errors.Is(err, ErrLeaseLost) != (one.atOnce || !one.running) {
				t.Error("who works on it", err)
			}
			found := must[*Whole](t)(s.Whole(ctx, held.Job))
			if found.Ended != map[bool]string{false: Stopped, true: Aborted}[one.atOnce] || found.Done != 1 || found.Total != 3 {
				t.Errorf("%+v", found)
			}
			if one.atOnce || !one.running { // and the rest goes on without a wait
				if job := claim(t, s, start); job == nil || job.Job != held.Job {
					t.Error(job)
				}
			}
		})
	}
	// Nothing has begun yet.
	s, _ := filled(t)
	for _, job := range []int64{offer(t, s, 1, 1), must[int64](t)(s.Estimate(ctx, Order{Repository: 1, Head: "w"}, start))} {
		err := s.StopWhole(ctx, job, false, start)
		if again := s.StopWhole(ctx, job, true, start); (err != nil) != (job == 1) || !errors.Is(again, ErrUnknown) || state(t, s, job) != "skipped" {
			t.Error(job, err, again, state(t, s, job)) // the second estimate has replaced the offer
		}
	}
	pull := add(t, s, Order{Repository: 1, Number: 1, Head: "x", Ready: start})
	if err := s.StopWhole(ctx, pull, true, start); !errors.Is(err, ErrUnknown) || state(t, s, pull) != "waiting" {
		t.Error("the review of a pull request is stopped", err)
	}
}

// @relation(REV-127, scope=function)
func TestPartsAreLeft(t *testing.T) {
	s, _ := filled(t)
	held := begunWhole(t, s)
	if err := s.LeaveParts(ctx, held.Lease, "first", 0); err != nil || states(t, s, held.Job) != "done begun left" {
		t.Error(err, states(t, s, held.Job))
	}
	if err := s.LeaveParts(ctx, held.Lease, "second", 1); err != nil || states(t, s, held.Job) != "done begun left" {
		t.Error("a finished part is lost", err, states(t, s, held.Job))
	}
	if err := s.LeaveParts(ctx, held.Lease, "second", 2); err != nil || states(t, s, held.Job) != "done left left" {
		t.Error(err, states(t, s, held.Job))
	}
	if found := must[*Whole](t)(s.Whole(ctx, held.Job)); found.Ended != "first" {
		t.Error(found.Ended)
	}
	if got := must[[]Batch](t)(s.Abandoned(ctx)); len(got) != 1 || s.reserved(t, held.Job) != 0 {
		t.Error(got, s.reserved(t, held.Job))
	}
	s, _ = filled(t)
	held = begunWhole(t, s)
	if err := s.LeaveAllParts(ctx, held.Lease, "x"); err != nil || states(t, s, held.Job) != "done left left" {
		t.Error(err, states(t, s, held.Job))
	}
	// After a stop, a part without an answer does not begin again.
	s, _ = filled(t)
	job := offer(t, s, 1, 1, 1)
	if err := s.StartWhole(ctx, job, Start{At: start}, half, start); err != nil {
		t.Fatal(err)
	}
	held = claim(t, s, start)
	must[Verdict](t)(s.BeginPart(ctx, held.Lease, 1, 1, plain, start))
	if err := errors.Join(s.StopWhole(ctx, job, false, start), s.LaterPart(ctx, held.Lease, 1, start, true)); err != nil || states(t, s, job) != "left left" {
		t.Error(err, states(t, s, job))
	}
}

// @relation(REV-103, scope=function)
func TestContinueAWholeRepository(t *testing.T) {
	s, _ := filled(t)
	price := func(model string, lines int) (Money, error) {
		if model != "m" {
			return 0, errors.New("another model")
		}
		return Money(lines), nil
	}
	if _, err := s.ContinueWhole(ctx, 1, price, start); !errors.Is(err, ErrUnknown) {
		t.Error("there is nothing to go on with", err)
	}
	held := begunWhole(t, s)
	if err := errors.Join(s.LeaveAllParts(ctx, held.Lease, "x"), s.KeepReview(ctx, held.Lease, Review{Data: []byte(`{"a":1}`)}, true, start), s.KeepIssue(ctx, held.Job, 8)); err != nil {
		t.Fatal(err)
	}
	offer(t, s, 1, 1) // an estimate that nobody confirms does not matter
	next := must[int64](t)(s.ContinueWhole(ctx, 1, price, start))
	if found := must[Offered](t)(s.WholeJob(ctx, next)); found != (Offered{1, "offered", 500}) {
		t.Errorf("%+v", found)
	}
	parts := must[[]Part](t)(s.Parts(ctx, next))
	if len(parts) != 2 || parts[0].Number != 1 || parts[0].Files[0] != "2.py" || parts[1].Files[0] != "3.py" {
		t.Errorf("%+v", parts)
	}
	if err := s.StartWhole(ctx, next, Start{At: start}, half, start); err != nil {
		t.Fatal(err)
	}
	job := claim(t, s, start)
	if job.Job != next || job.Head != "w" || job.Model != "m" {
		t.Errorf("%+v", job)
	}
	must[Verdict](t)(s.BeginPart(ctx, job.Lease, 2, 1, plain, start))
	if err := s.KeepPart(ctx, job.Lease, 2, []byte(`{"n":3}`), 1); err != nil {
		t.Fatal(err)
	}
	if found := must[*Whole](t)(s.Whole(ctx, next)); found.Done != 2 || found.Total != 3 || found.LeftOut[0] != "large" {
		t.Errorf("%+v", found)
	}
	if done := must[[]json.RawMessage](t)(s.DoneParts(ctx, next)); len(done) != 2 || string(done[0]) != `{"n":1}` || string(done[1]) != `{"n":3}` {
		t.Errorf("%s", done)
	}
	results := must[[]OnPlatform](t)(s.WholeResults(ctx, next))
	if len(results) != 2 || results[0].Issue != 8 || string(results[0].Data) != `{"a":1}` || results[1].Data != nil || results[0].Mark == results[1].Mark || results[1].Mark == "" {
		t.Errorf("%+v", results)
	}
}

// @relation(REV-128, scope=function)
func TestInactiveRepositoryBeginsNoOtherPart(t *testing.T) {
	s, _ := filled(t)
	must[any](t)(nil, s.Activate(ctx, 1, Publish))
	held := begunWhole(t, s)
	if err := errors.Join(s.Postpone(ctx, held.Lease, start.Add(time.Hour), ""), s.Deactivate(ctx, 1, start)); err != nil {
		t.Fatal(err)
	}
	if state(t, s, held.Job) != "waiting" || states(t, s, held.Job) != "done begun left" {
		t.Error(state(t, s, held.Job), states(t, s, held.Job))
	}
	if busy := must[bool](t)(s.IsBusy(ctx, 1)); !busy {
		t.Error("the service would lose its access before it is finished")
	}
	must[any](t)(nil, s.Activate(ctx, 2, Publish))
	job := offer(t, s, 2, 1)
	if err := s.Deactivate(ctx, 2, start); err != nil || state(t, s, job) != "skipped" {
		t.Error(err, state(t, s, job))
	}
}

// What a token has promised to a whole repository is not for its later reviews.
//
// @relation(REV-100, scope=function)
func TestLaterReviewsLeaveTheMoneyForTheParts(t *testing.T) {
	s, _ := filled(t)
	budget := Budget{Name: "x", Limit: Limit{Amount: 10 * Dollar}, MonthStartsOn: 1, Payer: "t"}
	wide := Limits{FiveHours: Limit{Amount: 99 * Dollar}, Week: Limit{Amount: 99 * Dollar}, Month: Limit{Amount: 99 * Dollar}, MonthStartsOn: 1, Also: []Budget{budget}}
	earlier := add(t, s, Order{Repository: 2, Number: 1, Head: "x", Payer: "t", Ready: start.Add(time.Second)})
	job := offer(t, s, 1, 4, 4)
	if err := s.StartWhole(ctx, job, Start{At: start, Payer: "t", Way: "api", Budget: &budget}, half, start); err != nil {
		t.Fatal(err)
	}
	later := add(t, s, Order{Repository: 1, Number: 2, Head: "x", Payer: "t", Ready: start})
	begin := func(want int64, estimate float64) Verdict {
		t.Helper()
		held := claim(t, s, start.Add(time.Second))
		if held == nil || held.Job != want {
			t.Fatal(held, want)
		}
		return must[Verdict](t)(s.Begin(ctx, held.Lease, dollars(estimate), wide, start))
	}
	if verdict := begin(earlier, 1); !verdict.Start {
		t.Error("an older review waits for a younger one", verdict)
	}
	if verdict := begin(later, 2); verdict.Start || !verdict.Held || verdict.Window != "x" || !verdict.Ready.Equal(start.Add(Poll)) {
		t.Errorf("only 1 $ is free: %+v", verdict)
	}
	held := claim(t, s, start)
	for part := 1; part <= 2; part++ {
		if verdict := must[Verdict](t)(s.BeginPart(ctx, held.Lease, part, 4*Dollar, wide, start)); !verdict.Start {
			t.Error("the parts do not get what was promised", part, verdict)
		}
	}
	if verdict := must[Verdict](t)(s.BeginPart(ctx, held.Lease, 1, 15*Dollar, wide, start)); verdict.Start || verdict.Held {
		t.Errorf("%+v", verdict)
	}
}

// @relation(REV-103, scope=function)
func TestOnlyTheResultIsMissing(t *testing.T) {
	s, _ := filled(t)
	price := func(string, int) (Money, error) { return 1, nil }
	job := offer(t, s, 1, 1)
	if err := s.StartWhole(ctx, job, Start{At: start}, half, start); err != nil {
		t.Fatal(err)
	}
	held := claim(t, s, start)
	must[Verdict](t)(s.BeginPart(ctx, held.Lease, 1, 1, plain, start))
	if err := errors.Join(s.KeepPart(ctx, held.Lease, 1, []byte(`{"n":1}`), 1), s.Finish(ctx, held.Lease, "failed", "x")); err != nil {
		t.Fatal(err)
	}
	next := must[int64](t)(s.ContinueWhole(ctx, 1, price, start))
	if found := must[*Whole](t)(s.Whole(ctx, next)); found.Done != 1 || found.Total != 1 || states(t, s, next) != "" {
		t.Errorf("%+v", found)
	}
	// That is free, so it also works for a token that has used more than its budget.
	spent := &Budget{Name: "x", Limit: Limit{Amount: -1}, MonthStartsOn: 1, Payer: "t"}
	if err := s.StartWhole(ctx, next, Start{At: start, Payer: "t", Way: "api", Budget: spent}, half, start); err != nil {
		t.Fatal(err)
	}
	if err := s.KeepReview(ctx, claim(t, s, start).Lease, Review{Data: []byte(`{}`)}, false, start); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ContinueWhole(ctx, 1, price, start); !errors.Is(err, ErrUnknown) {
		t.Error("nothing is left now", err)
	}
}

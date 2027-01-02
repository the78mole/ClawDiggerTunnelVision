package store

// @relation(REV-013, REV-022, REV-902, scope=file)

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/approval"
)

var (
	ctx   = context.Background()
	start = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	plain = Limits{FiveHours: Limit{Amount: 6 * Dollar}, Week: Limit{Amount: 23 * Dollar}, Month: Limit{Amount: 100 * Dollar}, MonthStartsOn: 1}
)

func open(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func must[T any](t *testing.T) func(T, error) T {
	return func(found T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
}

// filled has the repositories 1 and 2, and a job for every number, all in repository 1.
func filled(t *testing.T, numbers ...int) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a b%20?#.sqlite3")
	s := open(t, path)
	for i, name := range []string{"a/b", "a/c"} {
		if id, _ := see(t, s, hub, int64(i)+101, name); id != int64(i)+1 {
			t.Fatal(id)
		}
	}
	for _, number := range numbers {
		add(t, s, Order{Repository: 1, Number: number, Head: fmt.Sprint("h", number), Ready: start})
	}
	return s, path
}

const hub, lab = "https://github.com", "https://gitlab.com"

func see(t *testing.T, s *Store, platform string, number int64, name string) (int64, bool) {
	t.Helper()
	id, isNew, err := s.See(ctx, platform, number, name, start)
	if err != nil {
		t.Fatal(err)
	}
	return id, isNew
}

func add(t *testing.T, s *Store, order Order) int64 {
	t.Helper()
	id, _, err := s.Add(ctx, order, start)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func claim(t *testing.T, s *Store, now time.Time) *Job {
	t.Helper()
	return must[*Job](t)(s.Claim(ctx, now, time.Minute))
}

func state(t *testing.T, s *Store, job int64) (found string) {
	t.Helper()
	if err := s.db.QueryRow("SELECT state FROM jobs WHERE id = ?", job).Scan(&found); err != nil {
		t.Fatal(err)
	}
	return found
}

func TestFileIsPrivateAndKnowsItsVersion(t *testing.T) {
	s, path := filled(t, 1)
	for _, name := range []string{path, path + "-wal", path + "-shm"} {
		if facts, err := os.Stat(name); err != nil || facts.Mode().Perm() != 0o600 {
			t.Error(name, facts, err)
		}
	}
	if again := open(t, path); claim(t, again, start) == nil {
		t.Error("the job is gone after opening it again")
	}
	must[any](t)(nil, func() error { _, err := s.db.Exec("PRAGMA user_version = 99"); return err }())
	if _, err := Open(ctx, path); !errors.Is(err, ErrNewer) {
		t.Error(err)
	}
}

func TestNameThatSomebodyElseTakesOver(t *testing.T) {
	s, _ := filled(t, 1)
	if id, isNew := see(t, s, hub, 101, "a/New"); id != 1 || isNew {
		t.Error("a new name makes a new repository")
	}
	if _, err := s.Repository(ctx, hub, "a/b"); !errors.Is(err, ErrUnknown) {
		t.Error("the old name still works:", err)
	}
	if id := must[int64](t)(s.Repository(ctx, hub, "A/new")); id != 1 {
		t.Error(id)
	}
	other, isNew := see(t, s, hub, 103, "A/NEW")
	if !isNew || other == 1 {
		t.Error("another repository counts as the old one")
	}
	if id := must[int64](t)(s.Repository(ctx, hub, "a/new")); id != other {
		t.Error(id)
	}
	if job := claim(t, s, start); job.Repository != 1 {
		t.Error("the job has moved to", job.Repository)
	}
	for _, name := range []string{"", "a", "a/../b"} {
		if _, _, err := s.See(ctx, hub, 4, name, start); err == nil {
			t.Errorf("%q is accepted", name)
		}
	}
	if _, _, err := s.See(ctx, "", 4, "a/x", start); err == nil {
		t.Error("a repository without a platform")
	}
}

func TestPlatformsDoNotMix(t *testing.T) {
	s, _ := filled(t, 1)
	id, isNew := see(t, s, lab, 101, "a/b") // the same number and name as on GitHub
	if !isNew || id == 1 {
		t.Fatal(id, isNew)
	}
	if github := must[int64](t)(s.Repository(ctx, hub, "a/b")); github != 1 {
		t.Error("GitLab has taken the name on GitHub:", github)
	}
	add(t, s, Order{Repository: id, Number: 1, Head: "h1", Ready: start})
	if first, second := claim(t, s, start), claim(t, s, start); first == nil || second == nil || first.Repository == second.Repository {
		t.Error(first, second)
	}
}

func TestBudgetsBesidesTheLimits(t *testing.T) {
	s, _ := filled(t)
	jobs := map[string]*Job{}
	for i, one := range []Order{{Repository: 1, Payer: "mole"}, {Repository: 1}, {Repository: 2, Payer: "mole"}, {Repository: 2}} {
		one.Number, one.Head, one.Ready = i+1, "x", start
		add(t, s, one)
		jobs[fmt.Sprint(one.Repository, one.Payer)] = claim(t, s, start)
	}
	with := func(budget Budget) Limits {
		limits := plain
		budget.MonthStartsOn = 1
		limits.Also = []Budget{budget}
		return limits
	}
	two := Limit{2 * Dollar, true}
	ofRepository, ofPayer := with(Budget{Name: "a/b", Limit: two, Repository: 1}), with(Budget{Name: "mole", Limit: two, Payer: "mole"})
	begin := func(job string, estimate Money, limits Limits) bool {
		t.Helper()
		return must[Verdict](t)(s.Begin(ctx, jobs[job].Lease, estimate, limits, start)).Start
	}
	if !begin("1mole", 3*Dollar/2, ofRepository) {
		t.Fatal("no room in an empty budget")
	}
	// What the first one has reserved counts only where it belongs.
	for job, limits := range map[string]Limits{"1": ofRepository, "2mole": ofPayer} {
		if begin(job, Dollar, limits) {
			t.Error(job, "gets a part of the budget that is reserved")
		}
	}
	if !begin("2", Dollar, ofRepository) || !begin("2mole", Dollar, ofRepository) {
		t.Error("the budget of a repository holds up another one")
	}
	if err := s.Spend(ctx, jobs["1mole"].Lease, Used{Model: "m"}, 3*Dollar/2, start); err != nil {
		t.Fatal(err)
	}
	request := func(job string, limits Limits) Verdict {
		t.Helper()
		return must[Verdict](t)(s.Request(ctx, jobs[job].Lease, Dollar/2+1, limits, start))
	}
	if verdict := request("2mole", ofPayer); verdict.Start || !verdict.Hard || !verdict.Ready.Equal(time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)) {
		t.Error(verdict)
	}
	if !request("2", ofPayer).Start || !request("2mole", ofRepository).Start || request("1", ofRepository).Start {
		t.Error("the cost counts for the wrong budget")
	}
	last := must[[]Window](t)(s.Windows(ctx, ofPayer, start))
	if window := last[len(last)-1]; window.Name != "mole" || window.Used != 3*Dollar/2 {
		t.Error(window)
	}
}

func TestOneJobForEveryCommit(t *testing.T) {
	s, _ := filled(t)
	first := add(t, s, Order{Repository: 1, Number: 1, Head: "x", Ready: start})
	id, isNew, err := s.Add(ctx, Order{Repository: 1, Number: 1, Head: "x", Ready: start}, start)
	if id != first || isNew || err != nil {
		t.Error(id, isNew, err)
	}
	asked := add(t, s, Order{Repository: 1, Number: 1, Head: "x", Requested: true, Ready: start})
	pushed := add(t, s, Order{Repository: 1, Number: 1, Head: "y", Ready: start})
	if state(t, s, first) != "superseded" || state(t, s, asked) != "superseded" || state(t, s, pushed) != "waiting" {
		t.Error("older jobs still wait")
	}
	if _, _, err := s.Add(ctx, Order{Repository: 9, Number: 1, Head: "x"}, start); err == nil {
		t.Error("a job for an unknown repository")
	}
}

func TestOrderOfTheQueue(t *testing.T) {
	s, _ := filled(t)
	offer(t, s, 1, 10)
	must[any](t)(nil, s.StartWhole(ctx, 1, Start{At: start}, nil, start))
	add(t, s, Order{Repository: 1, Number: 1, Head: "x", Ready: start})
	must[int64](t)(s.Estimate(ctx, Order{Repository: 2, Head: "x"}, start)) // this one only counts files
	add(t, s, Order{Repository: 1, Number: 2, Head: "x", Ready: start})
	add(t, s, Order{Repository: 1, Number: 3, Head: "x", Ready: start.Add(time.Minute)})
	add(t, s, Order{Repository: 1, Number: 4, Head: "x", Force: true, Ready: start})
	for _, want := range []int{4, 1, 0, 2, 0} {
		if job := claim(t, s, start); job == nil || job.Number != want {
			t.Fatal(job, "instead of", want)
		}
	}
	if job := claim(t, s, start); job != nil {
		t.Error("too early:", job.Number)
	}
}

func TestTwoWorkersNeverHaveTheSamePullRequest(t *testing.T) {
	s, _ := filled(t, 1)
	first := claim(t, s, start)
	add(t, s, Order{Repository: 1, Number: 1, Head: "pushed", Ready: start})
	add(t, s, Order{Repository: 2, Number: 1, Head: "other repository", Ready: start})
	if job := claim(t, s, start); job == nil || job.Repository != 2 {
		t.Fatal(job)
	}
	if job := claim(t, s, start); job != nil {
		t.Error("a second worker for the same pull request")
	}
	if err := s.Finish(ctx, first.Lease, "done", ""); err != nil {
		t.Fatal(err)
	}
	if job := claim(t, s, start); job == nil || job.Head != "pushed" {
		t.Error(job)
	}
}

func TestWorkerThatDisappears(t *testing.T) {
	s, _ := filled(t, 1)
	old := claim(t, s, start)
	if err := s.Paid(ctx, old.Lease, "", Used{Model: "x"}, 0, Place{0, 1}, []byte("paid"), start); err != nil {
		t.Fatal(err)
	}
	if err := s.Alive(ctx, old.Lease, start.Add(50*time.Second), time.Minute); err != nil {
		t.Fatal(err)
	}
	if job := claim(t, s, start.Add(time.Minute)); job != nil {
		t.Error("taken away although it gave a sign of life")
	}
	now := start.Add(2 * time.Minute)
	job := claim(t, s, now)
	if job == nil || job.Job != old.Job || job.Crashes != 1 {
		t.Fatal(job)
	}
	if data := must[[]byte](t)(s.Answer(ctx, job.Job, 0, 1)); string(data) != "paid" {
		t.Errorf("%s", data)
	}
	// The old worker was only slow, and must not disturb the new one.
	for name, err := range map[string]error{
		"alive": s.Alive(ctx, old.Lease, now, time.Hour), "finish": s.Finish(ctx, old.Lease, "done", ""),
		"postpone": s.Postpone(ctx, old.Lease, now, ""), "answer": s.Paid(ctx, old.Lease, "", Used{Model: "x"}, 0, Place{0, 1}, []byte("x"), start),
	} {
		if !errors.Is(err, ErrLeaseLost) {
			t.Error(name, err)
		}
	}
	if _, err := s.Begin(ctx, old.Lease, Dollar, plain, now); !errors.Is(err, ErrLeaseLost) {
		t.Error("begin", err)
	}
	if _, err := s.Request(ctx, old.Lease, Dollar, plain, now); !errors.Is(err, ErrLeaseLost) {
		t.Error("request", err)
	}
	// But what it has cost is paid.
	if err := s.Spend(ctx, old.Lease, Used{Model: "m"}, Dollar, now); err != nil {
		t.Error(err)
	}
	if cost := must[Money](t)(s.Cost(ctx, job.Job)); cost != Dollar {
		t.Error(cost)
	}
	if err := s.Finish(ctx, job.Lease, "done", ""); err != nil {
		t.Error(err)
	}
}

func TestJobThatKillsItsWorkers(t *testing.T) {
	s, _ := filled(t, 1, 2)
	now := start
	seen := 0
	for job := claim(t, s, now); job != nil && seen < 10; job = claim(t, s, now) {
		if job.Number == 1 {
			seen++
		} else if err := s.Finish(ctx, job.Lease, "done", ""); err != nil {
			t.Fatal(err)
		}
		now = now.Add(2 * time.Minute)
	}
	if seen != MaxCrashes || state(t, s, 1) != "failed" || state(t, s, 2) != "done" {
		t.Error(seen, state(t, s, 1), state(t, s, 2))
	}
}

func TestPostponeAndStates(t *testing.T) {
	s, _ := filled(t, 1)
	job := claim(t, s, start)
	if err := s.Postpone(ctx, job.Lease, start.Add(time.Hour), "later"); err != nil {
		t.Fatal(err)
	}
	if claim(t, s, start.Add(59*time.Minute)) != nil {
		t.Error("too early")
	}
	job = claim(t, s, start.Add(time.Hour))
	if job == nil || job.Crashes != 0 {
		t.Fatal(job)
	}
	for _, wrong := range []string{"", "running", "waiting", "nonsense"} {
		if s.Finish(ctx, job.Lease, wrong, "") == nil {
			t.Errorf("ends as %q", wrong)
		}
	}
}

func TestManyWorkersShareTheQueue(t *testing.T) {
	numbers := []int{}
	for number := 1; number <= 40; number++ {
		numbers = append(numbers, number)
	}
	_, path := filled(t, numbers...)
	var mutex sync.Mutex
	var workers sync.WaitGroup
	seen := map[int]int{}
	for range 6 {
		s := open(t, path) // like a process of its own
		workers.Go(func() {
			for {
				job, err := s.Claim(ctx, start, time.Minute)
				if err != nil {
					t.Error(err)
				}
				if job == nil || err != nil {
					return
				}
				mutex.Lock()
				seen[job.Number]++
				mutex.Unlock()
				if err := s.Finish(ctx, job.Lease, "done", ""); err != nil {
					t.Error(err)
				}
			}
		})
	}
	workers.Wait()
	for _, number := range numbers {
		if seen[number] != 1 {
			t.Errorf("job %d was done %d times", number, seen[number])
		}
	}
}

// @relation(REV-027, scope=function)
func TestBeginReservesTheEstimate(t *testing.T) {
	s, _ := filled(t, 1, 2, 3)
	first, second := claim(t, s, start), claim(t, s, start)
	begin := func(job *Job, estimate Money, limits Limits) Verdict {
		t.Helper()
		return must[Verdict](t)(s.Begin(ctx, job.Lease, estimate, limits, start))
	}
	if verdict := begin(first, 4*Dollar, plain); !verdict.Start {
		t.Fatal(verdict)
	}
	if verdict := begin(second, 3*Dollar, plain); verdict.Start || verdict.Hard || !verdict.Ready.Equal(start.Add(Poll)) {
		t.Error("the rest of the limit is given twice:", verdict)
	}
	if verdict := begin(second, 2*Dollar, plain); !verdict.Start {
		t.Error(verdict)
	}
	// What is spent does not count twice, once as the estimate and once as the cost.
	if err := s.Spend(ctx, first.Lease, Used{Model: "m"}, 3*Dollar, start); err != nil {
		t.Fatal(err)
	}
	third := claim(t, s, start)
	if verdict := begin(third, Dollar/100, plain); verdict.Start {
		t.Error("6 dollars are reserved or spent already")
	}
	if err := s.Finish(ctx, first.Lease, "done", ""); err != nil {
		t.Fatal(err)
	}
	if verdict := begin(third, Dollar, plain); !verdict.Start {
		t.Error("the reservation stays after the end:", verdict)
	}
	if verdict := begin(claimForced(t, s), 7*Dollar, plain); !verdict.Start {
		t.Error("force does not help:", verdict)
	}
}

func claimForced(t *testing.T, s *Store) *Job {
	t.Helper()
	add(t, s, Order{Repository: 2, Number: 9, Head: "x", Requested: true, Force: true, Ready: start})
	return claim(t, s, start)
}

func TestHardLimits(t *testing.T) {
	hard := plain
	hard.FiveHours.Hard = true
	s, _ := filled(t, 1)
	job := claimForced(t, s)
	if verdict := must[Verdict](t)(s.Begin(ctx, job.Lease, 7*Dollar, hard, start)); verdict.Start || !verdict.Hard || !verdict.Ready.IsZero() {
		t.Error("force exceeds a hard limit:", verdict)
	}
	if verdict := must[Verdict](t)(s.Begin(ctx, job.Lease, 5*Dollar, hard, start)); !verdict.Start {
		t.Fatal(verdict)
	}
	if err := s.Paid(ctx, job.Lease, "", Used{Model: "m"}, 5*Dollar+Dollar/2, Place{}, []byte("x"), start); err != nil {
		t.Fatal(err)
	}
	// A review that has begun goes on, until a request could exceed the limit.
	if verdict := must[Verdict](t)(s.Begin(ctx, job.Lease, 5*Dollar, hard, start)); !verdict.Start {
		t.Error(verdict)
	}
	if verdict := must[Verdict](t)(s.Request(ctx, job.Lease, Dollar/2, hard, start)); !verdict.Start {
		t.Error(verdict)
	}
	verdict := must[Verdict](t)(s.Request(ctx, job.Lease, Dollar/2+1, hard, start))
	if verdict.Start || !verdict.Hard || !verdict.Ready.Equal(start.Add(5*time.Hour)) {
		t.Error(verdict)
	}
	if verdict := must[Verdict](t)(s.Request(ctx, job.Lease, 50*Dollar, plain, start)); !verdict.Start {
		t.Error("a soft limit stops a request:", verdict)
	}
}

func TestWorkersCannotExceedAHardLimitTogether(t *testing.T) {
	numbers := []int{1, 2, 3, 4, 5, 6}
	_, path := filled(t, numbers...)
	hard := plain
	hard.Week = Limit{3 * Dollar, true}
	var workers sync.WaitGroup
	for range numbers {
		s := open(t, path)
		job := claim(t, s, start)
		workers.Go(func() {
			for range 20 {
				most := Money(rand.IntN(int(Dollar/2))) + 1
				verdict, err := s.Request(ctx, job.Lease, most, hard, start)
				if err != nil {
					t.Error(err)
					return
				}
				if verdict.Start {
					if err := s.Spend(ctx, job.Lease, Used{Model: "m"}, most, start); err != nil {
						t.Error(err)
					}
				}
			}
		})
	}
	workers.Wait()
	week := must[[]Window](t)(open(t, path).Windows(ctx, hard, start))[1]
	if week.Used > 3*Dollar || week.Used < 2*Dollar {
		t.Error(week.Used)
	}
}

func TestRequestOfAWorkerThatDisappearedStillCounts(t *testing.T) {
	s, _ := filled(t, 1, 2)
	hard := plain
	hard.FiveHours = Limit{Dollar, true}
	request := func(job *Job, most Money, now time.Time) bool {
		t.Helper()
		return must[Verdict](t)(s.Request(ctx, job.Lease, most, hard, now)).Start
	}
	gone, other := claim(t, s, start), must[*Job](t)(s.Claim(ctx, start, time.Hour))
	if !request(gone, Dollar, start) {
		t.Fatal("no room in an empty window")
	}
	now := start.Add(2 * time.Minute)
	again := claim(t, s, now)
	if again == nil || again.Job != gone.Job {
		t.Fatal(again)
	}
	if request(other, Dollar/10, now) || request(again, Dollar/10, now) {
		t.Error("the answer for the earlier worker can still come and cost money")
	}
	if err := s.Spend(ctx, gone.Lease, Used{Model: "m"}, Dollar/2, now); err != nil {
		t.Fatal(err)
	}
	if !request(again, Dollar/2, now) || request(other, 1, now) {
		t.Error("what was spent takes the place of what was reserved")
	}
	if later := now.Add(RequestLife); !request(other, Dollar/2, later) {
		t.Error("a request without an answer holds up the others for ever")
	}
}

func TestReviewsThatHaveBegunDoNotHoldUpEachOther(t *testing.T) {
	s, _ := filled(t, 1, 2)
	hard := plain
	hard.Month = Limit{2 * Dollar, true}
	jobs := []*Job{claim(t, s, start), claim(t, s, start)}
	for _, job := range jobs {
		if !must[Verdict](t)(s.Begin(ctx, job.Lease, Dollar, hard, start)).Start {
			t.Fatal("no room for the estimate")
		}
	}
	for i, cost := range []Money{Dollar / 2, 0} {
		if err := s.Paid(ctx, jobs[i].Lease, "", Used{Model: "m"}, cost, Place{}, []byte("x"), start); err != nil {
			t.Fatal(err)
		}
	}
	for _, job := range jobs {
		if verdict := must[Verdict](t)(s.Begin(ctx, job.Lease, 3*Dollar/2, hard, start)); !verdict.Start {
			t.Error(verdict)
		}
	}
}

func TestForcedJobEndsASlowWorkerOfTheSamePullRequest(t *testing.T) {
	s, _ := filled(t, 1)
	slow := claim(t, s, start)
	add(t, s, Order{Repository: 1, Number: 1, Head: "x", Requested: true, Force: true, Ready: start})
	now := start.Add(2 * time.Minute)
	forced := claim(t, s, now)
	if forced == nil || !forced.Force {
		t.Fatal(forced)
	}
	if err := s.Alive(ctx, slow.Lease, now, time.Hour); !errors.Is(err, ErrLeaseLost) {
		t.Error("two workers for one pull request:", err)
	}
	if got := state(t, s, slow.Job); got != "superseded" {
		t.Error(got)
	}
	if job := claim(t, s, now); job != nil {
		t.Error(job)
	}
}

func TestPushThatIsTakenBack(t *testing.T) {
	s, _ := filled(t)
	first := add(t, s, Order{Repository: 1, Number: 1, Head: "x", Ready: start})
	second := add(t, s, Order{Repository: 1, Number: 1, Head: "y", Ready: start})
	id, isNew, err := s.Add(ctx, Order{Repository: 1, Number: 1, Head: "x", Ready: start}, start)
	if id != first || !isNew || err != nil {
		t.Error(id, isNew, err)
	}
	if state(t, s, first) != "waiting" || state(t, s, second) != "superseded" {
		t.Error(state(t, s, first), state(t, s, second))
	}
	job := claim(t, s, start)
	if err := s.Finish(ctx, job.Lease, "done", ""); err != nil {
		t.Fatal(err)
	}
	if _, isNew, _ := s.Add(ctx, Order{Repository: 1, Number: 1, Head: "x", Ready: start}, start); isNew {
		t.Error("reviewed twice")
	}
}

func TestCommitThatComesBackIsTheNewest(t *testing.T) {
	for _, ends := range []string{"postponed", "disappeared"} {
		s, _ := filled(t)
		back := add(t, s, Order{Repository: 1, Number: 1, Head: "x", Ready: start})
		gone := add(t, s, Order{Repository: 1, Number: 1, Head: "y", Ready: start})
		worker := claim(t, s, start)
		if worker.Job != gone {
			t.Fatal(worker.Head)
		}
		add(t, s, Order{Repository: 1, Number: 1, Head: "x", Ready: start})
		now := start.Add(2 * time.Minute)
		if ends == "postponed" {
			if err := s.Postpone(ctx, worker.Lease, start, "a limit"); err != nil {
				t.Fatal(err)
			}
		}
		for job := claim(t, s, now); job != nil; job = claim(t, s, now) {
			if job.Head == "x" {
				if err := s.Finish(ctx, job.Lease, "done", ""); err != nil {
					t.Fatal(err)
				}
			} else if ends == "postponed" || state(t, s, back) == "done" {
				t.Fatal(ends, ": the commit that is gone is reviewed")
			} else {
				now = now.Add(2 * time.Minute) // first the earlier job goes on, and its worker disappears once more
			}
		}
		if state(t, s, back) != "done" || state(t, s, gone) == "waiting" {
			t.Error(ends, state(t, s, back), state(t, s, gone))
		}
	}
}

func TestRequestsCountOnlyForTheirBudget(t *testing.T) {
	for _, one := range []struct {
		other Order
		room  bool
	}{{Order{Repository: 1}, false}, {Order{Repository: 1, Payer: "mole"}, false}, {Order{Repository: 2}, true}, {Order{Repository: 2, Payer: "mole"}, true}} {
		s, _ := filled(t, 1)
		mine := claim(t, s, start)
		one.other.Number, one.other.Head, one.other.Ready = 2, "x", start
		add(t, s, one.other)
		other := claim(t, s, start)
		limits := plain
		limits.Also = []Budget{{Name: "a/b", Limit: Limit{Dollar, true}, MonthStartsOn: 1, Repository: 1}}
		if !must[Verdict](t)(s.Request(ctx, other.Lease, 3*Dollar/5, limits, start)).Start {
			t.Fatal("no room in an empty budget")
		}
		if got := must[Verdict](t)(s.Request(ctx, mine.Lease, 3*Dollar/5, limits, start)).Start; got != one.room {
			t.Errorf("next to a request of %+v: %v", one.other, got)
		}
	}
}

// The windows are kept up to date with every request. They have to be the same as if all spending was read again.
func TestWindowsFitToTheSpending(t *testing.T) {
	s, _ := filled(t, 1)
	job := claim(t, s, start)
	type entry struct {
		at   time.Time
		cost Money
	}
	all := []entry{}
	now := start
	for range 300 {
		now = now.Add(time.Duration(rand.IntN(5*3600)) * time.Second)
		one := entry{now, Money(rand.IntN(1000))}
		if err := s.Spend(ctx, job.Lease, Used{Model: "m"}, one.cost, now); err != nil {
			t.Fatal(err)
		}
		all = append(all, one)
		for _, at := range []time.Time{now, now.Add(3 * time.Hour)} {
			for i, window := range must[[]Window](t)(s.Windows(ctx, plain, at))[:2] {
				var began time.Time
				var used Money
				for _, one := range all {
					if began.IsZero() || !one.at.Before(began.Add(rolling[i].length)) {
						began, used = one.at, 0
					}
					used += one.cost
				}
				resets := began.Add(rolling[i].length)
				if !at.Before(resets) {
					used, resets = 0, time.Time{}
				}
				if window.Used != used || !window.Resets.Equal(resets) {
					t.Fatalf("%s at %s: %s until %s, instead of %s until %s", window.Name, at, window.Used, window.Resets, used, resets)
				}
			}
		}
	}
}

func TestMonth(t *testing.T) {
	for _, one := range []struct {
		day      int
		now      string
		want     string
		nextWant string
	}{
		{1, "2027-01-01T00:00:00Z", "2027-01-01", "2027-02-01"},
		{15, "2027-01-14T23:59:59Z", "2026-12-15", "2027-01-15"},
		{28, "2027-02-28T00:00:00Z", "2027-02-28", "2027-03-28"},
		{1, "2027-01-01T00:30:00+01:00", "2026-12-01", "2027-01-01"},
	} {
		now := must[time.Time](t)(time.Parse(time.RFC3339, one.now))
		begin := monthBegan(one.day, now)
		if begin.Format(time.DateOnly) != one.want || begin.AddDate(0, 1, 0).Format(time.DateOnly) != one.nextWant {
			t.Error(one, begin)
		}
	}
	s, _ := filled(t, 1)
	job := claim(t, s, start)
	for _, at := range []time.Time{start.AddDate(0, -1, 0), start} {
		if err := s.Spend(ctx, job.Lease, Used{Model: "m"}, Dollar, at); err != nil {
			t.Fatal(err)
		}
	}
	if month := must[[]Window](t)(s.Windows(ctx, plain, start))[2]; month.Used != Dollar {
		t.Error(month.Used)
	}
}

func TestWrongAmounts(t *testing.T) {
	s, _ := filled(t, 1)
	job := claim(t, s, start)
	if s.Spend(ctx, job.Lease, Used{Model: "m"}, -1, start) == nil {
		t.Error("negative cost")
	}
	if _, err := s.Begin(ctx, job.Lease, -1, plain, start); err == nil {
		t.Error("negative estimate")
	}
	for _, most := range []Money{0, -1} {
		if _, err := s.Request(ctx, job.Lease, most, plain, start); err == nil {
			t.Error("a request for nothing")
		}
	}
}

func TestReviewedCommitIsNotReviewedAgainAfterAWishWasReplaced(t *testing.T) {
	s, _ := filled(t, 1)
	if err := s.Finish(ctx, claim(t, s, start).Lease, "done", ""); err != nil {
		t.Fatal(err)
	}
	add(t, s, Order{Repository: 1, Number: 1, Head: "h1", Requested: true, Payer: "mole", Ready: start})
	gone := add(t, s, Order{Repository: 1, Number: 1, Head: "y", Ready: start})
	other := add(t, s, Order{Repository: 1, Number: 2, Head: "y", Ready: start})
	if known := must[bool](t)(s.SettleOn(ctx, 1, 1, "new")); known || state(t, s, gone) != "waiting" {
		t.Error("an unknown commit counts as reviewed")
	}
	if known := must[bool](t)(s.SettleOn(ctx, 1, 1, "h1")); !known || state(t, s, gone) != "superseded" || state(t, s, other) != "waiting" {
		t.Error(known, state(t, s, gone), state(t, s, other))
	}
	id, isNew, err := s.Add(ctx, Order{Repository: 1, Number: 1, Head: "h1", Ready: start}, start)
	if id != 1 || isNew || err != nil || state(t, s, 1) != "done" {
		t.Error(id, isNew, err, state(t, s, 1))
	}
}

// A replaced job gives its part of the limits back, and has to fit into them again if its commit comes back.
func TestReplacedJobKeepsNoReservation(t *testing.T) {
	s, _ := filled(t, 1)
	if err := s.Finish(ctx, claim(t, s, start).Lease, "done", ""); err != nil {
		t.Fatal(err)
	}
	y := Order{Repository: 1, Number: 1, Head: "y", Ready: start}
	add(t, s, y)
	job := claim(t, s, start)
	if !must[Verdict](t)(s.Begin(ctx, job.Lease, 5*Dollar, plain, start)).Start {
		t.Fatal("no room in an empty window")
	}
	if err := s.Postpone(ctx, job.Lease, start, "later"); err != nil {
		t.Fatal(err)
	}
	add(t, s, Order{Repository: 2, Number: 1, Head: "other", Ready: start.Add(time.Minute)})
	must[bool](t)(s.SettleOn(ctx, 1, 1, "h1"))
	other := claim(t, s, start.Add(time.Minute))
	if verdict := must[Verdict](t)(s.Begin(ctx, other.Lease, 5*Dollar, plain, start)); !verdict.Start {
		t.Error("the replaced job still holds a part of the limit:", verdict)
	}
	add(t, s, y)
	if verdict := must[Verdict](t)(s.Begin(ctx, claim(t, s, start).Lease, 5*Dollar, plain, start)); verdict.Start {
		t.Error("counts as begun, and so ignores what others have reserved")
	}
}

// What was spent for an order still counts for the one who pays, also if its commit comes back.
func TestOrderKeepsItsPayer(t *testing.T) {
	s, _ := filled(t)
	ordered := add(t, s, Order{Repository: 1, Number: 1, Head: "x", Requested: true, Payer: "mole", Ready: start})
	job := claim(t, s, start)
	if err := s.Spend(ctx, job.Lease, Used{Model: "m"}, Dollar, start); err != nil {
		t.Fatal(err)
	}
	if err := s.Postpone(ctx, job.Lease, start, "later"); err != nil {
		t.Fatal(err)
	}
	add(t, s, Order{Repository: 1, Number: 1, Head: "y", Ready: start})
	if again := add(t, s, Order{Repository: 1, Number: 1, Head: "x", Ready: start}); again == ordered {
		t.Error("the order is used again")
	}
	limits := plain
	limits.Also = []Budget{{Name: "mole", Limit: Limit{Dollar, true}, MonthStartsOn: 1, Payer: "mole"}}
	if all := must[[]Window](t)(s.Windows(ctx, limits, start)); all[len(all)-1].Used != Dollar {
		t.Error(all)
	}
}

func TestReviewsForApprovals(t *testing.T) {
	s, _ := filled(t, 1)
	if found, err := s.Written(ctx, 1, 1, "h1"); err != nil || !found.Busy || found.Base != "" {
		t.Error(found, err)
	}
	if found, err := s.Written(ctx, 1, 9, "h1"); found != nil || err != nil {
		t.Error(found, err)
	}
	job := claim(t, s, start)
	if err := s.KeepReview(ctx, job.Lease, Review{Base: "b", Unread: []string{"go.sum"}, Findings: 1, Data: []byte("{}")}, true, start); err != nil {
		t.Fatal(err)
	}
	if err := s.KeepReview(ctx, job.Lease, Review{Base: "b"}, true, start); !errors.Is(err, ErrLeaseLost) {
		t.Error("a second result for the same job:", err)
	}
	if list, waiting, err := s.LastList(ctx, 1, 1); list != nil || !waiting || err != nil {
		t.Error(list, waiting, err)
	}
	if err := s.FinishPost(ctx, job.Job, Posted{State: "done", Verdict: "ok", Pending: 1, Conversations: map[int64]bool{5097545801: false}}); err != nil {
		t.Fatal(err)
	}
	if list, _, err := s.LastList(ctx, 1, 1); err != nil || list.Job != job.Job || len(list.Conversations) != 1 {
		t.Error(list, err)
	}
	found := must[any](t)(s.Written(ctx, 1, 1, "h1"))
	if got := fmt.Sprintf("%+v", found); got != "&{Base:b State:done Verdict:ok Pending:1 Unread:[go.sum] Busy:false}" {
		t.Error(got)
	}
	// Nothing that is reviewed is new in the next commit, so the review also holds for that one, but for no other.
	add(t, s, Order{Repository: 1, Number: 1, Head: "h2", Ready: start})
	if err := s.KeepSame(ctx, claim(t, s, start).Lease, "b2", nil, "nothing new"); err != nil {
		t.Fatal(err)
	}
	for head, base := range map[string]string{"h1": "b", "h2": "b2", "h3": ""} {
		if found, err := s.Written(ctx, 1, 1, head); err != nil || found.Base != base {
			t.Error(head, found, err)
		}
	}
}

func TestSkippedOrderReplacesNothingThatHasBegun(t *testing.T) {
	for _, paid := range []bool{true, false} {
		s, _ := filled(t, 1)
		job := claim(t, s, start)
		if paid {
			if err := s.Paid(ctx, job.Lease, "", Used{Model: "x"}, 0, Place{0, 0}, []byte("x"), start); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.Postpone(ctx, job.Lease, start, "later"); err != nil {
			t.Fatal(err)
		}
		skipped := add(t, s, Order{Repository: 1, Number: 1, Head: "x", Skip: "paused", Ready: start})
		want := "superseded"
		if paid {
			want = "waiting"
		}
		if got := state(t, s, job.Job); got != want || state(t, s, skipped) != "skipped" {
			t.Error(paid, got, state(t, s, skipped))
		}
		dropped, err := s.DropWaiting(ctx, 1, nil, "closed")
		if len(dropped) != 0 || err != nil {
			t.Error("a review that has begun is dropped:", dropped, err)
		}
		if going, err := s.Hurry(ctx, job.Job, Order{Comment: 5, Payer: "", Way: "", Force: false}, nil, start); going != paid || err != nil {
			t.Error(going, err)
		}
	}
}

func TestNotesNeverReachAnotherRepository(t *testing.T) {
	s, _ := filled(t)
	if err := s.AddNote(ctx, 1, 3, "secret", start); err != nil {
		t.Fatal(err)
	}
	if note, err := s.NextNote(ctx, lab, start); note != nil || err != nil {
		t.Error("on another platform:", note, err)
	}
	if note, err := s.NextNote(ctx, hub, start); note == nil || note.Repository != "a/b" || err != nil {
		t.Error(note, err)
	}
	see(t, s, hub, 999, "a/b")
	if note, err := s.NextNote(ctx, hub, start); note != nil || err != nil {
		t.Error("would be written for somebody else:", note, err)
	}
}

// Two platforms can give their comments the same number.
func TestCommandsBelongToTheirRepository(t *testing.T) {
	s, _ := filled(t)
	if err := s.FinishCommand(ctx, 1, 77, 3, "review", "mole", "", start); err != nil {
		t.Fatal(err)
	}
	for repository, want := range map[int64]bool{1: true, 2: false} {
		if done := must[bool](t)(s.CommandDone(ctx, repository, 77)); done != want {
			t.Error(repository, done)
		}
	}
}

func TestWhatAReviewKeeps(t *testing.T) {
	s, _ := filled(t, 1)
	ctx, job := t.Context(), claim(t, s, start)
	if job.Begun || job.Kept != (Kept{}) || job.Attempts != 0 {
		t.Errorf("%+v", job)
	}
	kept := Kept{Model: "m", Marker: "x", Batched: time.UnixMilli(5)}
	earlier, later := `{"steps":["a","b"],"done":1}`, `{"steps":["a","b"],"done":2}`
	for _, err := range []error{s.Keep(ctx, job.Lease, kept), s.KeepProgress(ctx, job.Lease, []byte(later)), s.KeepProgress(ctx, job.Lease, []byte(earlier)),
		s.Renew(ctx, job.Lease, "t", "T", "B"), s.Retry(ctx, job.Lease, start, "down")} {
		if err != nil {
			t.Error(err)
		}
	}
	var progress string
	if err := s.db.QueryRowContext(ctx, "SELECT progress FROM jobs WHERE id = ?", job.Job).Scan(&progress); err != nil || progress != later {
		t.Error(progress, err)
	}
	old := job.Lease
	job = claim(t, s, start)
	if job.Kept != kept || job.Attempts != 1 || job.Reason != "down" || job.Target != "t" || job.Title != "T" || job.Body != "B" || job.Crashes != 0 {
		t.Errorf("%+v", job)
	}
	for name, err := range map[string]error{"keep": s.Keep(ctx, old, Kept{}), "progress": s.KeepProgress(ctx, old, []byte("{}")),
		"renew": s.Renew(ctx, old, "", "", ""), "retry": s.Retry(ctx, old, start, "")} {
		if !errors.Is(err, ErrLeaseLost) {
			t.Error(name, err)
		}
	}
	if job := claim(t, s, start.Add(2*time.Hour)); job.Attempts != 1 {
		t.Error("the attempt of another worker counts", job.Attempts)
	}
}

// @relation(REV-014, REV-051, scope=function)
func TestSizesAndTold(t *testing.T) {
	s, _ := filled(t, 1)
	ctx, job := t.Context(), claim(t, s, start)
	tell := func(always bool, want int) {
		t.Helper()
		if err := s.AddNoteOnce(ctx, job.Repository, job.Number, "limit", "text", always, start); err != nil {
			t.Error(err)
		}
		found := 0
		for {
			note, err := s.NextNote(ctx, "https://github.com", start)
			if err != nil {
				t.Fatal(err)
			}
			if note == nil {
				break
			}
			if found++; always {
				err = s.GiveUpNote(ctx, *note) // nobody has read it
			} else {
				err = s.RemoveNote(ctx, note.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		if found != want {
			t.Errorf("%d notes instead of %d", found, want)
		}
	}
	tell(false, 1)
	tell(false, 0)
	tell(true, 1)
	tell(false, 1)
	if before, err := s.Before(ctx, job); before != nil || err != nil {
		t.Error(before, err)
	}
	if err := s.Spend(ctx, job.Lease, Used{Model: "m"}, 7, start); err != nil {
		t.Fatal(err)
	}
	if err := s.KeepReview(ctx, job.Lease, Review{Base: "b", Unread: []string{"x"}, Model: "m", Lines: 9, Data: []byte("{}"), Text: "T"}, false, start); err != nil {
		t.Fatal(err)
	}
	tell(false, 1) // after a review, the next wait is news
	if sizes, err := s.Sizes(ctx, "m"); err != nil || len(sizes) != 1 || sizes[0] != (Size{9, 7}) {
		t.Error(sizes, err)
	}
	if sizes, err := s.Sizes(ctx, "other"); err != nil || len(sizes) != 0 {
		t.Error(sizes, err)
	}
	add(t, s, Order{Repository: job.Repository, Number: job.Number, Head: "next", Ready: start})
	if before, err := s.Before(ctx, claim(t, s, start)); err != nil || before == nil || before.Job != job.Job || len(before.Unread) != 1 {
		t.Error(before, err)
	}
	if _, number, name, err := s.Place(ctx, job.Repository); number == 0 || name == "" || err != nil {
		t.Error(number, name, err)
	}
	if _, _, _, err := s.Place(ctx, 999); !errors.Is(err, ErrUnknown) {
		t.Error(err)
	}
}

func TestWaitingReviewsDoNotHoldUpEachOther(t *testing.T) {
	s, _ := filled(t, 1, 2)
	limits := plain
	limits.Month = Limit{Amount: 5 * Dollar}
	jobs := []*Job{claim(t, s, start), claim(t, s, start)}
	for _, job := range jobs {
		_ = must[Verdict](t)(s.Begin(ctx, job.Lease, 3*Dollar, plain, start))
		if err := s.Retry(ctx, job.Lease, start, "the first request has failed"); err != nil {
			t.Fatal(err)
		}
	}
	job := claim(t, s, start)
	if verdict := must[Verdict](t)(s.Begin(ctx, job.Lease, 3*Dollar, limits, start)); !verdict.Start {
		t.Error("waits for one that waits for it:", verdict)
	}
	// With an answer, the rest stays reserved.
	if err := s.Paid(ctx, job.Lease, "", Used{Model: "m"}, Dollar, Place{}, []byte("x"), start); err != nil {
		t.Fatal(err)
	}
	if err := s.Postpone(ctx, job.Lease, start.Add(time.Hour), "x"); err != nil {
		t.Fatal(err)
	}
	other := claim(t, s, start)
	if verdict := must[Verdict](t)(s.Begin(ctx, other.Lease, 3*Dollar, limits, start)); verdict.Start {
		t.Error("takes what a review that has begun still needs:", verdict)
	}
}

func TestTakingOverABatch(t *testing.T) {
	s, _ := filled(t)
	id, _ := see(t, s, "https://github.com", 77, "a/payer")
	budget := Budget{Name: "x", Limit: Limit{Amount: 10 * Dollar}, Payer: "one", MonthStartsOn: 1}
	many := Limit{Amount: 100 * Dollar}
	wide := Limits{FiveHours: many, Week: many, Month: many, MonthStartsOn: 1}
	var begunJobs []int64
	for number := range 2 { // each has an estimate of 5 $ with batches, of which 1 $ is spent
		add(t, s, Order{Repository: id, Number: number + 1, Head: "x", Ready: start})
		job := claim(t, s, start)
		_ = must[Verdict](t)(s.Begin(ctx, job.Lease, 5*Dollar, wide, start))
		if err := errors.Join(s.Keep(ctx, job.Lease, Kept{Model: "m", Batched: start}), s.Paid(ctx, job.Lease, "", Used{Model: "m"}, Dollar, Place{}, []byte("x"), start),
			s.Postpone(ctx, job.Lease, start.Add(time.Hour), "")); err != nil {
			t.Fatal(err)
		}
		begunJobs = append(begunJobs, job.Job)
	}
	take := func(job int64) (bool, error) {
		return s.Hurry(ctx, job, Order{Payer: "one", Way: "api"}, &budget, start)
	}
	if going, err := take(begunJobs[0]); !going || err != nil {
		t.Fatal(going, err)
	}
	if rest := must[Money](t)(s.Left(ctx, budget, start, 0)); rest != Dollar { // the rest costs up to 9 $ without batches
		t.Error(rest)
	}
	var over *OverBudget
	if going, err := take(begunJobs[1]); going || !errors.As(err, &over) || over.Needed != 9*Dollar || over.Left != Dollar {
		t.Error(going, err)
	}
	if latest := must[*Seen](t)(s.Latest(ctx, id, 2)); latest.Requested {
		t.Error("taken over all the same")
	}
}

func TestBatchStaysWithItsPayer(t *testing.T) {
	s, _ := filled(t)
	id, _ := see(t, s, "https://github.com", 77, "a/payer")
	add(t, s, Order{Repository: id, Number: 1, Head: "x", Payer: "one", Ready: start})
	job := claim(t, s, start)
	if err := s.Ordered(ctx, job.Lease, Batch{ID: "b", Job: job.Job, Model: "m"}, 1, Place{}, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := s.Postpone(ctx, job.Lease, start.Add(time.Hour), ""); err != nil {
		t.Fatal(err)
	}
	if going := must[bool](t)(s.Hurry(ctx, job.Job, Order{Comment: 0, Payer: "two", Way: "api", Force: false}, nil, start)); !going {
		t.Fatal("not taken over")
	}
	if err := s.Settle(ctx, Batch{ID: "b", Job: job.Job, Model: "m"}, Used{Model: "m"}, 5, start); err != nil {
		t.Fatal(err)
	}
	job = claim(t, s, start)
	if err := s.Spend(ctx, job.Lease, Used{Model: "m"}, 3, start); err != nil || job.Way != "api" {
		t.Fatal(job.Way, err)
	}
	limits := plain
	for _, payer := range []string{"one", "two"} {
		limits.Also = append(limits.Also, Budget{Name: payer, Payer: payer, MonthStartsOn: 1})
	}
	windows := must[[]Window](t)(s.Windows(ctx, limits, start))
	if one, two := windows[len(windows)-2].Used, windows[len(windows)-1].Used; one != 5 || two != 3 {
		t.Error(one, two)
	}
}

// A is pushed, and B replaces it before its review. Then somebody pushes A again, so the job with the lower number is newer.
func TestReviewOfACommitThatComesBackIsTheNewest(t *testing.T) {
	s, _ := filled(t)
	id, _ := see(t, s, "https://github.com", 77, "a/back")
	first := add(t, s, Order{Repository: id, Number: 1, Head: "A", Ready: start})
	second := add(t, s, Order{Repository: id, Number: 1, Head: "B", Ready: start})
	review := func(want int64) *Job {
		t.Helper()
		job := claim(t, s, start)
		if job == nil || job.Job != want {
			t.Fatalf("%+v instead of %d", job, want)
		}
		before := must[*Earlier](t)(s.Before(ctx, job))
		if (want == first) != (before != nil) || before != nil && before.Job != second {
			t.Errorf("before %d: %+v", want, before)
		}
		if err := s.KeepReview(ctx, job.Lease, Review{Base: "b", Findings: 1, Model: "m", Data: []byte(`{"findings":[{}]}`)}, true, start); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishPost(ctx, job.Job, Posted{State: "done", Verdict: job.Head, Pending: 1}); err != nil {
			t.Fatal(err)
		}
		return job
	}
	review(second)
	if again := add(t, s, Order{Repository: id, Number: 1, Head: "A", Ready: start}); again != first {
		t.Fatal("another job for the same commit", again)
	}
	review(first)
	if last := must[int64](t)(s.LastReview(ctx, id, 1)); last != first {
		t.Error(last)
	}
	if list, _, err := s.LastList(ctx, id, 1); err != nil || list == nil || list.Job != first {
		t.Error(list, err)
	}
	if written := must[*approval.Review](t)(s.Written(ctx, id, 1, "A")); written == nil || written.Verdict != "A" || written.Base == "" {
		t.Errorf("%+v", written)
	}
}

func TestWhereAReviewComesFrom(t *testing.T) {
	s, _ := filled(t)
	var jobs []int64
	for _, head := range []string{"one", "two"} {
		job, _, err := s.Add(ctx, Order{Repository: 1, Number: 77, Head: head, Ready: start}, start)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.WhereFrom(ctx, job); !errors.Is(err, ErrUnknown) {
			t.Error("there is no review yet", err)
		}
		for held := claim(t, s, start); ; held = claim(t, s, start) {
			if held.Job == job {
				if err := s.KeepReview(ctx, held.Lease, Review{Data: []byte("{}"), Settings: []byte("{}")}, true, start); err != nil {
					t.Fatal(err)
				}
				break
			}
		}
		jobs = append(jobs, job)
	}
	for i, job := range jobs {
		if name, hasNewer, err := s.WhereFrom(ctx, job); name == "" || hasNewer != (i == 0) || err != nil {
			t.Error(i, name, hasNewer, err)
		}
	}
}

// A program that waits for the result of its order gets an answer, also if the service has ended in between.
//
// @relation(REV-132, scope=function)
func TestInterruptedActionsEnd(t *testing.T) {
	s, _ := filled(t)
	if err := s.BeginAction(ctx, Action{ID: "a", Token: "t", Way: "api", Name: "review", State: "running"}, start); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Interrupted(ctx, start); err != nil {
		t.Fatal(err)
	}
	if found, err := s.Action(ctx, "a", "t"); err != nil || found.State != "failed" || !strings.Contains(found.Answer, "interrupted") {
		t.Errorf("%+v %v", found, err)
	}
}

// @relation(REV-013, scope=function)
func TestRaisedLimitsHoldAtOnce(t *testing.T) {
	s, _ := filled(t)
	later := start.Add(6 * 24 * time.Hour)
	for number, reason := range []string{1: LimitMark + "1.00 $ are needed", 2: "the answer came late", 3: LimitMark + "1.00 $ are needed"} {
		if reason == "" {
			continue
		}
		if _, _, err := s.Add(ctx, Order{Repository: 1, Number: 900 + number, Head: "h", Ready: start}, start); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, "UPDATE jobs SET ready = ?, reason = ? WHERE number = ?", millis(later), reason, 900+number); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Interrupted(ctx, start); err != nil {
		t.Fatal(err)
	}
	for number, want := range map[int]time.Time{901: start, 902: later, 903: start} {
		var ready int64
		if err := s.db.QueryRowContext(ctx, "SELECT ready FROM jobs WHERE number = ?", number).Scan(&ready); err != nil || ready != millis(want) {
			t.Error(number, time.UnixMilli(ready), err)
		}
	}
}

// At the first start, the check whether the service is alive may open the database in the same moment.
//
// @relation(REV-022, scope=function)
func TestNewDatabaseIsOpenedByManyAtOnce(t *testing.T) {
	for range 40 {
		path := filepath.Join(t.TempDir(), "x.db")
		failed := make(chan error, 6)
		for range cap(failed) {
			go func() {
				s, err := Open(t.Context(), path)
				if err == nil {
					err = s.Close()
				}
				failed <- err
			}()
		}
		for range cap(failed) {
			if err := <-failed; err != nil {
				t.Error(err)
			}
		}
	}
}

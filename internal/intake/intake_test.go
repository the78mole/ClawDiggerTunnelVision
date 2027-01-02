package intake

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/approval"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/github"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/starter"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
)

const (
	bot  = "digger[bot]"
	repo = "a/b"
)

var ctx = context.Background()

// world is an invented GitHub with one repository, a clock, and the real database.
type world struct {
	t       *testing.T
	folder  string
	intake  *Intake
	store   *store.Store
	limits  store.Limits
	now     time.Time
	number  int64 // of the repository
	pulls   []platform.Pull
	files   map[string]string
	groups  map[string]string
	spoken  []platform.Spoken
	remarks []platform.Placed
	talks   map[int64]platform.Conversation
	given   []platform.Approval
	checks  map[string]string
	changed []string
	base    string
	fail    map[string]error // by the name of the function
	done    []string         // what was written
	looks   int
	offered []string // settings files
	onSeen  func()
}

func (w *world) ProposeFile(_ context.Context, name, path, text, branch, _, _ string) (string, error) {
	w.offered = append(w.offered, name+" "+path+" "+branch)
	if text != starter.Text {
		w.t.Error("another file")
	}
	return "https://github.com/a/b/pull/9", w.fail["ProposeFile"]
}

func newWorld(t *testing.T, more string) *world {
	t.Helper()
	folder := t.TempDir()
	for _, name := range []string{"control", "wake"} {
		if err := os.Mkdir(filepath.Join(folder, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	w := &world{t: t, folder: folder, now: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC), number: 101, files: map[string]string{},
		groups: map[string]string{"mole": platform.Maintainers, "helper": platform.Collaborators}, talks: map[int64]platform.Conversation{},
		checks: map[string]string{"Tests": "passed", "Release": "skipped"}, changed: []string{"b.py"}, base: "b1", fail: map[string]error{}}
	settings, err := config.Parse(fmt.Sprintf("github: {app_id: 1, private_key_file: /k}\nrepositories: [a/b]\ndata: %[1]s\ncontrol: %[1]s/control\nwake: %[1]s/wake\n%[2]s",
		folder, more))
	if err != nil {
		t.Fatal(err)
	}
	if w.store, err = store.Open(ctx, filepath.Join(folder, "db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.store.Close() })
	w.intake = New(settings, w, w.store, func() time.Time { return w.now })
	return w
}

// started has looked once, and writes.
func started(t *testing.T, more string) *world {
	t.Helper()
	w := newWorld(t, "publish: [a/b]\n"+more)
	w.poll()
	return w
}

func (w *world) poll() {
	w.intake.Poll(ctx)
	w.intake.WriteNotes(ctx)
}

func (w *world) push(number int, head string, change ...func(*platform.Pull)) {
	pull := platform.Pull{Number: number, RepositoryNumber: w.number, Head: head, Base: "t0", BaseBranch: "main", Title: "T", Open: true, Author: "mole", AuthorID: 7}
	for _, one := range change {
		one(&pull)
	}
	w.pulls = slices.DeleteFunc(w.pulls, func(other platform.Pull) bool { return other.Number == number })
	w.pulls = append(w.pulls, pull)
}

// review does the waiting jobs with this number of findings, and writes them to the platform.
func (w *world) review(findings int) {
	w.t.Helper()
	for {
		job, err := w.store.Claim(ctx, w.now, time.Hour)
		if err != nil {
			w.t.Fatal(err)
		}
		if job == nil {
			return
		}
		if err := w.store.KeepReview(ctx, job.Lease, store.Review{Base: "b1", Findings: findings, Data: []byte("{}")}, true, w.now); err != nil {
			w.t.Fatal(err)
		}
		w.written(job.Job, findings)
	}
}

// written brings the list of findings on the platform up to date.
func (w *world) written(job int64, findings int) {
	w.t.Helper()
	closed, pending := map[int64]bool{}, 0
	for i := range findings {
		comment := job*10 + int64(i)
		if _, known := w.talks[comment]; !known {
			w.talks[comment] = platform.Conversation{ID: fmt.Sprint("T", comment)}
			w.remarks = append(w.remarks, platform.Placed{Post: platform.Post{ID: comment, Author: bot}})
		}
		if closed[comment] = w.talks[comment].Closed; !closed[comment] {
			pending++
		}
	}
	if err := w.store.FinishPost(ctx, job, store.Posted{State: "done", Verdict: "ok", Pending: pending, Conversations: closed}); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) latest(number int) *store.Seen {
	w.t.Helper()
	id, err := w.store.Repository(ctx, config.GitHub, repo)
	if err != nil {
		w.t.Fatal(err)
	}
	found, err := w.store.Latest(ctx, id, number)
	if err != nil {
		w.t.Fatal(err)
	}
	return found
}

func (w *world) expect(number int, head, state, reason string) {
	w.t.Helper()
	if got := w.latest(number); got == nil || got.Head != head || got.State != state || got.Reason != reason {
		w.t.Errorf("#%d is %+v instead of %s %s %q", number, got, head, state, reason)
	}
}

func (w *world) say(text, author string) {
	id := int64(1000 + len(w.spoken))
	at := w.now.Add(time.Duration(len(w.spoken)+1) * time.Second).Format(time.RFC3339)
	w.spoken = append(w.spoken, platform.Spoken{Post: platform.Post{ID: id, Author: author, Text: text}, Number: 1, AuthorID: account(author), Created: at, Updated: at})
}

func account(name string) int64 { return int64(len(name)) + 3 }

// take gives what was written since the last time.
func (w *world) take() []string {
	done := w.done
	w.done = nil
	return done
}

func (w *world) wrote(want ...string) {
	w.t.Helper()
	got := w.take()
	if len(got) != len(want) {
		w.t.Fatalf("wrote %q instead of %q", got, want)
	}
	for i := range got {
		if !strings.Contains(got[i], want[i]) {
			w.t.Errorf("wrote %q instead of %q", got[i], want[i])
		}
	}
}

// known is what the database has about the repository.
func (w *world) known() store.Known {
	w.t.Helper()
	found, err := w.intake.store.Known(ctx, "https://github.com", "a/b")
	if err != nil {
		w.t.Fatal(err)
	}
	return found
}

func (w *world) pause() {
	w.t.Helper()
	if err := w.intake.store.Pause(ctx, w.known().ID, w.now); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) endPause() {
	w.t.Helper()
	if err := w.intake.store.EndPause(ctx, w.known().ID); err != nil {
		w.t.Fatal(err)
	}
}

// What the intake asks the platform.

func (w *world) OwnName(context.Context) (string, error) { return bot, w.fail["OwnName"] }

func (w *world) Number(context.Context, string) (int64, error) { return w.number, w.fail["Number"] }

func (w *world) OpenPulls(context.Context, string) ([]platform.Pull, error) {
	w.looks++
	open := []platform.Pull{}
	for _, pull := range w.pulls {
		if pull.Open {
			open = append(open, pull)
		}
	}
	return open, w.fail["OpenPulls"]
}

func (w *world) Pull(_ context.Context, _ string, number int) (platform.Pull, error) {
	for _, pull := range w.pulls {
		if pull.Number == number {
			return pull, w.fail["Pull"]
		}
	}
	return platform.Pull{}, &github.Error{Status: 404, Text: "no pull request"}
}

func (w *world) File(_ context.Context, _, path string) (string, bool, error) {
	text, exists := w.files[path]
	return text, exists, w.fail["File"]
}

func (w *world) NewestCommit(context.Context, string, string) (string, error) {
	return "t1", w.fail["NewestCommit"]
}

func (w *world) Group(_ context.Context, _, login string, _ int64) (string, error) {
	if group := w.groups[login]; group != "" {
		return group, w.fail["Group"]
	}
	return platform.Outside, w.fail["Group"]
}

func (w *world) Comments(context.Context, string, int) ([]platform.Post, error) {
	posts := []platform.Post{}
	for _, one := range w.done {
		if text, found := strings.CutPrefix(one, "comment 1: "); found {
			posts = append(posts, platform.Post{Author: bot, Text: text})
		}
	}
	return posts, w.fail["Comments"]
}

func (w *world) Spoken(_ context.Context, _, since string) ([]platform.Spoken, error) {
	found := []platform.Spoken{}
	for _, one := range w.spoken {
		if one.Updated >= since {
			found = append(found, one)
		}
	}
	return found, w.fail["Spoken"]
}

func (w *world) Remarks(context.Context, string, int) ([]platform.Placed, error) {
	return w.remarks, w.fail["Remarks"]
}

func (w *world) Conversations(context.Context, string, int) (map[int64]platform.Conversation, error) {
	return w.talks, w.fail["Conversations"]
}

func (w *world) CloseConversation(_ context.Context, _, id string) error {
	if err := w.fail["CloseConversation"]; err != nil {
		return err
	}
	for comment, talk := range w.talks {
		if talk.ID == id {
			talk.Closed = true
			w.talks[comment] = talk
		}
	}
	w.done = append(w.done, "close "+id)
	return nil
}

func (w *world) WriteComment(_ context.Context, _ string, number int, text string, _ int64) error {
	// A connection can also end after GitHub has done it.
	if w.fail["before WriteComment"] == nil {
		w.done = append(w.done, fmt.Sprintf("comment %d: %s", number, text))
	}
	if err := w.fail["before WriteComment"]; err != nil {
		return err
	}
	return w.fail["after WriteComment"]
}

func (w *world) RewriteReview(_ context.Context, _ string, _ int, review int64, text string) error {
	if err := w.fail["RewriteReview"]; err != nil {
		return err
	}
	for i := range w.given {
		if w.given[i].ID == review {
			w.given[i].Text = text
		}
	}
	return nil
}

func (w *world) MarkSeen(_ context.Context, _ string, comment int64) error {
	w.done = append(w.done, fmt.Sprint("seen ", comment))
	if w.onSeen != nil {
		w.onSeen()
	}
	return w.fail["MarkSeen"]
}

func (w *world) Approvals(_ context.Context, _ string, number int) ([]platform.Approval, error) {
	if err := w.fail[fmt.Sprint("Approvals ", number)]; err != nil || number != 1 {
		return nil, err
	}
	return slices.Clone(w.given), w.fail["Approvals"]
}

func (w *world) Approve(_ context.Context, _ string, _ int, commit, text string) error {
	if err := w.fail["Approve"]; err != nil {
		return err
	}
	w.given = append(w.given, platform.Approval{Post: platform.Post{ID: int64(500 + len(w.given)), Author: bot, Text: text}, Commit: commit, Stands: true})
	return nil
}

func (w *world) Dismiss(_ context.Context, _ string, _ int, review int64, reason string) error {
	if err := w.fail["Dismiss"]; err != nil {
		return err
	}
	for i := range w.given {
		if w.given[i].ID == review {
			w.given[i].Stands = false
		}
	}
	w.done = append(w.done, "dismiss: "+reason)
	return nil
}

func (w *world) MergeBase(context.Context, string, string, string) (string, error) {
	return w.base, w.fail["MergeBase"]
}

func (w *world) ChangedFiles(context.Context, string, int) ([]string, error) {
	return w.changed, w.fail["ChangedFiles"]
}

func (w *world) CI(context.Context, string, string) (map[string]string, error) {
	return w.checks, w.fail["CI"]
}

// Finding pull requests --------------------------------------------------

// @relation(REV-001, REV-128, scope=function)
func TestOnlyWhatIsNewIsReviewed(t *testing.T) {
	w := newWorld(t, "")
	w.push(1, "old")
	w.poll()
	w.expect(1, "old", "before", "was open before the service started")
	w.push(1, "older push")
	w.push(2, "new")
	w.push(3, "draft", func(p *platform.Pull) { p.Draft = true })
	w.poll()
	w.expect(1, "old", "before", "was open before the service started")
	w.expect(2, "new", "waiting", "")
	if w.latest(3) != nil {
		t.Error("a draft is reviewed")
	}
	if job, _ := w.store.Claim(ctx, w.now.Add(4*time.Minute), time.Hour); job != nil {
		t.Error("does not wait for further pushes")
	}
	job, err := w.store.Claim(ctx, w.now.Add(5*time.Minute), time.Hour)
	if err != nil || job.Target != "t1" || job.Title != "T" || job.Group != platform.Maintainers {
		t.Errorf("%+v %v", job, err)
	}
	w.push(2, "during the review")
	w.poll()
	w.expect(2, "new", "running", "")
	if err := w.store.Finish(ctx, job.Lease, "done", ""); err != nil {
		t.Fatal(err)
	}
	w.poll()
	w.expect(2, "during the review", "waiting", "")
}

// @relation(REV-045, scope=function)
func TestClosedAndOpenedAgain(t *testing.T) {
	w := started(t, "")
	w.push(1, "x")
	w.poll()
	w.pulls[0].Open = false
	w.poll()
	w.expect(1, "x", "skipped", closed)
	w.pulls[0].Open = true
	w.poll()
	w.expect(1, "x", "waiting", "")
	w.push(1, "y")
	w.poll()
	w.push(1, "x") // the push is taken back
	w.poll()
	w.expect(1, "x", "waiting", "")
}

// What a person has asked for, and what has begun and only waits for its next attempt, is also finished after the merge.
//
// @relation(REV-045, scope=function)
func TestClosedPullRequestKeepsSomeReviews(t *testing.T) {
	w := started(t, "")
	for number := range 3 {
		w.push(number+1, "x")
	}
	w.poll()
	w.say("@digger review", "mole")
	w.spoken[0].Number = 2
	w.now = w.now.Add(time.Hour)
	job, err := w.store.Claim(ctx, w.now, time.Hour)
	if err != nil || job == nil || job.Number != 1 {
		t.Fatal(job, err)
	}
	if err := errors.Join(w.store.Paid(ctx, job.Lease, "", store.Used{Model: "m"}, store.Dollar, store.Place{}, []byte("x"), w.now), w.store.Retry(ctx, job.Lease, w.now.Add(time.Hour), "busy")); err != nil {
		t.Fatal(err)
	}
	w.poll()
	for i := range w.pulls {
		w.pulls[i].Open = false
	}
	w.poll()
	w.expect(1, "x", "waiting", "busy")
	w.expect(2, "x", "waiting", "")
	w.expect(3, "x", "skipped", closed)
}

// @relation(REV-054, scope=function)
func TestListFollowsTheConversations(t *testing.T) {
	w := started(t, "")
	w.push(1, "x")
	w.poll()
	w.now = w.now.Add(time.Hour)
	w.review(2)
	again := func() *store.Post {
		t.Helper()
		post, err := w.store.NextPost(ctx, config.GitHub, w.now)
		if err != nil {
			t.Fatal(err)
		}
		return post
	}
	w.poll()
	if again() != nil {
		t.Error("the list is written again for nothing")
	}
	first := w.remarks[0].ID
	for _, isClosed := range []bool{true, false} {
		w.talks[first] = platform.Conversation{ID: w.talks[first].ID, Closed: isClosed}
		w.poll()
		if post := again(); post == nil || post.Job != w.latestReview() {
			t.Fatalf("closed: %v, but the list stays as it is: %+v", isClosed, post)
		}
		if order, err := w.store.ClaimGuide(ctx, w.now, time.Hour); order != nil || err != nil {
			t.Error("a model is asked for it", order, err)
		}
		w.written(w.latestReview(), 2)
		w.poll()
		if again() != nil {
			t.Error("again and again")
		}
	}
	if job, err := w.store.Claim(ctx, w.now.Add(time.Hour), time.Hour); job != nil || err != nil {
		t.Error("another review", job, err)
	}
	w.pulls[0].Open = false
	w.talks[first] = platform.Conversation{ID: w.talks[first].ID, Closed: true}
	w.poll()
	if again() != nil {
		t.Error("also for a closed pull request")
	}
}

// @relation(REV-020, REV-031, scope=function)
func TestWhoIsReviewed(t *testing.T) {
	w := newWorld(t, "people: {authors: [maintainers, outside], allow: [helper], block: [troll]}\n")
	w.poll()
	for number, author := range []string{"mole", "helper", "stranger", "troll"} {
		w.push(number+1, "x", func(p *platform.Pull) { p.Author, p.AuthorID = author, account(author) })
	}
	w.push(5, "x", func(p *platform.Pull) { p.Author, p.AuthorID = "renamed", account("troll") }) // the same account
	w.poll()
	for number, reason := range map[int]string{1: "", 2: "", 3: "", 4: "troll is not allowed to start reviews", 5: "renamed is not allowed to start reviews"} {
		state := "waiting"
		if reason != "" {
			state = "skipped"
		}
		w.expect(number, "x", state, reason)
	}
}

// @relation(REV-049, REV-119, scope=function)
func TestPause(t *testing.T) {
	w := started(t, "")
	w.pause()
	w.push(1, "x")
	w.poll()
	w.expect(1, "x", "skipped", paused)
	w.wrote("When the pause ends, it looks at this pull request by itself.")
	w.push(1, "y")
	w.say("@digger review", "mole")
	w.poll()
	w.expect(1, "y", "skipped", paused)
	w.wrote("seen 1000", "has not carried out the command") // not once more about the pause itself
	w.endPause()
	w.poll()
	w.expect(1, "y", "waiting", "")
	w.wrote()
}

func TestCommitThatComesBackDuringAPause(t *testing.T) {
	w := started(t, "")
	w.push(1, "x")
	w.say("@digger review deep force", "mole")
	w.poll()
	w.pause()
	w.push(1, "y")
	w.poll()
	w.push(1, "x")
	w.poll()
	w.expect(1, "x", "skipped", paused)
	w.endPause()
	w.poll()
	w.expect(1, "x", "waiting", "")
	if got := w.latest(1); got.Requested || got.Deep || got.Force {
		t.Errorf("an old wish of a person goes on: %+v", got)
	}
}

// Only a person has ordered a review of this commit, and a push has replaced that wish.
func TestWishOfAPersonIsNotUsedAgain(t *testing.T) {
	w := started(t, "")
	isDraft := func(p *platform.Pull) { p.Draft = true }
	w.push(1, "x", isDraft)
	w.say("@digger review deep force", "mole")
	w.poll()
	w.push(1, "y")
	w.poll()
	w.push(1, "x")
	w.poll()
	w.expect(1, "x", "waiting", "")
	if got := w.latest(1); got.Requested || got.Deep || got.Force {
		t.Errorf("%+v", got)
	}
}

// @relation(REV-128, scope=function)
func TestActivatedAgainBeginsAnew(t *testing.T) {
	w := newWorld(t, "")
	w.poll()
	w.push(1, "x")
	w.poll()
	w.now = w.now.Add(time.Hour)
	w.review(0)
	w.push(2, "y")
	if err := w.intake.store.Activate(ctx, w.known().ID, store.Publish); err != nil {
		t.Fatal(err)
	}
	w.push(1, "x2")
	w.poll()
	w.expect(1, "x2", "before", "was open before the service started")
	w.expect(2, "y", "before", "was open before the service started")
	w.push(3, "z")
	w.poll()
	w.expect(3, "z", "waiting", "")
}

// The name changes hands after the last look that has asked for its number, and there is no open pull request that would
// tell.
func TestNameChangesHandsBetweenTwoLooks(t *testing.T) {
	for _, next := range []func(*world){
		func(w *world) { w.intake.WriteNotes(ctx) }, // before any look
		func(w *world) { w.say("@digger guide", "mole"); w.intake.Poll(ctx); w.intake.WriteNotes(ctx) },
	} {
		w := started(t, "")
		w.push(1, "x")
		w.poll()
		w.now = w.now.Add(time.Hour)
		w.review(1)
		w.pulls[0].Open = false
		w.say("@digger help", "mole")
		w.fail["before WriteComment"] = &github.Error{Status: 502}
		w.poll()
		w.wrote("seen")
		delete(w.fail, "before WriteComment")
		w.number = 999
		w.now = w.now.Add(retries[0])
		w.intake.of(repo).until = w.now.Add(time.Hour)
		next(w)
		w.now = w.now.Add(24 * time.Hour)
		w.intake.WriteNotes(ctx)
		w.wrote()
	}
}

// Somebody else has taken over the name. Nothing of the earlier repository may reach it.
func TestNameOfAnotherRepository(t *testing.T) {
	w := started(t, "")
	w.push(1, "x")
	w.poll()
	w.review(1)
	w.number = 999
	w.push(1, "theirs")
	w.say("@digger guide", "mole")
	w.poll()
	w.expect(1, "theirs", "before", "was open before the service started")
	w.wrote()
	w.say("@digger guide", "mole")
	w.now = w.now.Add(time.Minute)
	w.say("@digger guide", "mole")
	w.poll()
	for _, text := range w.take() {
		if strings.Contains(text, "The guide is written again") {
			t.Error("knows a review of the earlier repository:", text)
		}
	}
}

// @relation(REV-071, scope=function)
func TestAnswersBringAReviewSooner(t *testing.T) {
	w := started(t, "quiet_minutes: 60\n")
	w.push(1, "x")
	w.poll()
	w.now = w.now.Add(time.Hour)
	w.review(2)
	w.push(1, "y")
	w.poll()
	ready := func(minutes int) bool {
		// A look that changes nothing: the lease ends at once.
		copied := w.now.Add(time.Duration(minutes) * time.Minute)
		id, _ := w.store.Repository(ctx, config.GitHub, repo)
		later, err := w.store.Shorten(ctx, id, 1, copied, false)
		if err != nil {
			t.Fatal(err)
		}
		return !later
	}
	if ready(59) {
		t.Error("comes sooner without an answer")
	}
	first, second := w.remarks[0].ID, w.remarks[1].ID
	w.talks[first] = platform.Conversation{ID: "a", Closed: true}
	w.poll()
	if ready(59) {
		t.Error("one finding has no answer")
	}
	w.written(w.latestReview(), 2)
	w.talks[second] = platform.Conversation{ID: "b", Answered: true}
	w.poll()
	if !ready(1) {
		t.Error("everything is answered, but it still waits")
	}
}

func (w *world) latestReview() int64 {
	w.t.Helper()
	id, err := w.store.Repository(ctx, config.GitHub, repo)
	if err != nil {
		w.t.Fatal(err)
	}
	job, err := w.store.LastReview(ctx, id, 1)
	if err != nil || job == 0 {
		w.t.Fatal(job, err)
	}
	return job
}

// Webhooks ----------------------------------------------------------------

// minutes gives the number of looks in this time.
func (w *world) minutes(count int) int {
	before := w.looks
	for range count {
		w.now = w.now.Add(time.Minute)
		w.intake.Poll(ctx)
	}
	return w.looks - before
}

func (w *world) webhook(name string) {
	w.t.Helper()
	if err := w.intake.notes.Name(name); err != nil {
		w.t.Fatal(err)
	}
	w.intake.Wake(ctx)
}

// @relation(REV-002, REV-123, scope=function)
func TestWebhookStartsALookAtOnce(t *testing.T) {
	w := started(t, "")
	w.push(1, "x")
	before := w.looks
	w.webhook("other/repo")
	w.intake.Wake(ctx)
	if w.looks != before {
		t.Error("looks without a reason")
	}
	w.webhook("A/B")
	w.intake.Wake(ctx)
	if w.looks != before+1 {
		t.Error(w.looks - before)
	}
	w.expect(1, "x", "waiting", "")
}

// @relation(REV-123, scope=function)
func TestLooksLessOftenOnlyWhileWebhooksArrive(t *testing.T) {
	w := started(t, "")
	steps := []struct {
		name string
		do   func()
		time int
		want int
	}{
		{"without webhooks", func() {}, 20, 20},
		{"once more soon", func() { w.webhook("a/b") }, 1, 1},
		{"then seldom", func() {}, 20, 2},
		{"the end of a pause", func() { w.pause() }, 10, 10},
		{"after it", func() { w.endPause(); w.minutes(1) }, 9, 0},
		{"after a failure", func() {
			w.fail["OpenPulls"] = &github.Error{Status: 502}
			w.webhook("a/b")
			delete(w.fail, "OpenPulls")
		}, 1, 1},
		{"a day without one", func() { w.now = w.now.Add(webhooksTrusted) }, 20, 20},
	}
	for _, step := range steps {
		step.do()
		if got := w.minutes(step.time); got != step.want {
			t.Errorf("%s: %d looks instead of %d", step.name, got, step.want)
		}
	}
}

func TestWhatNoWebhookTellsKeepsTheUsualPace(t *testing.T) {
	w := started(t, "")
	w.files[".clawdigger.yml"] = "approve: {enabled: true}"
	w.push(1, "x")
	w.webhook("a/b")
	w.now = w.now.Add(5 * time.Minute)
	if job, err := w.store.Claim(ctx, w.now, 24*time.Hour); job == nil || err != nil {
		t.Fatal(err)
	}
	w.push(1, "during the review")
	if got := w.minutes(5); got != 5 {
		t.Error("a push during a review is found late:", got)
	}
}

func TestNoteThatStaysDoesNotStartLooks(t *testing.T) {
	w := started(t, "")
	if err := os.MkdirAll(filepath.Join(w.folder, "wake", "a%2Fb", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	before := w.looks
	w.intake.Wake(ctx)
	w.intake.Wake(ctx)
	if w.looks != before {
		t.Error("looks again and again")
	}
}

// Commands ------------------------------------------------------------------

// @relation(REV-009, REV-027, scope=function)
func TestReviewOnCommand(t *testing.T) {
	w := started(t, "")
	w.push(1, "1234567890abcdef")
	w.poll()
	w.review(0)
	w.say("@digger review", "mole")
	w.poll()
	w.wrote("seen 1000", "The review of commit 1234567890ab is ordered (job 2).")
	w.expect(1, "1234567890abcdef", "waiting", "")
	w.poll()
	w.wrote() // the comment stands in the list again, because its time is the last one
	w.say("@digger review", "mole")
	w.poll()
	w.wrote("seen 1001", "(job 2)") // it still waits
	w.say("@digger review force", "mole")
	w.poll()
	w.wrote("seen 1002", "(job 3)")
	if got := w.latest(1); !got.Force || !got.Requested || got.Deep {
		t.Errorf("%+v", got)
	}
}

// @relation(REV-009, REV-020, REV-032, scope=function)
func TestWhoMayUseCommands(t *testing.T) {
	w := started(t, "people: {commands: [maintainers, collaborators], block: [troll]}\n")
	w.groups["troll"] = platform.Maintainers
	w.push(1, "x")
	for _, author := range []string{"stranger", "troll", "", bot} {
		w.say("@digger review", author)
	}
	w.say("@digger review deep", "helper")
	edited := w.spoken[4]
	edited.ID, edited.Author, edited.Updated = 77, "mole", edited.Updated+"x"
	ofIssue := w.spoken[4]
	ofIssue.ID, ofIssue.Author, ofIssue.Number = 78, "mole", 0
	w.spoken = append(w.spoken, edited, ofIssue)
	w.poll()
	w.wrote("seen 1004", "You may not start a deep review here.")
	if got := w.latest(1); got.Requested {
		t.Errorf("%+v", got)
	}
}

func TestGuideResolveAndHelp(t *testing.T) {
	w := started(t, "limits: {hard: [month]}\n")
	w.push(1, "x")
	w.say("@digger guide", "mole")
	w.poll()
	w.wrote("seen", "There is no review yet. Start one with `@digger review`.")
	w.now = w.now.Add(time.Hour)
	w.review(2)
	w.talks[9000] = platform.Conversation{ID: "of a person"}
	w.say("@digger resolve", "mole")
	w.poll()
	w.wrote("seen", "close T10", "close T11", "Closed conversations: 2.")
	w.say("@digger guide", "mole")
	w.say("@digger what?", "mole")
	w.poll()
	w.wrote("seen", "seen", "The guide is written again.", "- `@digger review force`: also beyond the soft limits")
}

func TestMissingRightIsNamed(t *testing.T) {
	w := started(t, "")
	w.files[".clawdigger.yml"] = "language: German"
	w.now = w.now.Add(time.Hour)
	w.push(1, "x")
	w.poll()
	w.now = w.now.Add(time.Hour)
	w.review(1)
	w.fail["CloseConversation"] = &github.Error{Status: 403, Text: "no permission"}
	w.fail["MarkSeen"] = &github.Error{Status: 403}
	w.say("@digger resolve", "mole")
	w.poll()
	w.wrote("seen", "Die Unterhaltungen bleiben offen: ")
	w.fail["Pull"] = &github.Error{Status: 422}
	w.say("@digger review", "mole")
	w.poll()
	w.wrote("seen", "GitHub hat abgelehnt: 422")
}

func TestCommandIsRepeatedAfterAFailure(t *testing.T) {
	for _, status := range []int{0, 429, 502} {
		w := started(t, "")
		w.push(1, "x")
		w.say("@digger review", "mole")
		w.fail["Pull"] = &github.Error{Status: status}
		w.poll()
		delete(w.fail, "Pull")
		w.take()
		w.poll()
		w.wrote("seen 1000", "is ordered")
	}
}

// @relation(REV-043, scope=function)
func TestCommandIsMarkedBeforeItIsCarriedOut(t *testing.T) {
	w := started(t, "")
	w.push(1, "x", func(p *platform.Pull) { p.Draft = true })
	w.say("Is this right?", "mole")
	w.say("@digger review", "mole")
	w.onSeen = func() {
		if w.latest(1) != nil {
			t.Error("the review is ordered already")
		}
	}
	w.poll()
	w.expect(1, "x", "waiting", "")
	w.wrote("seen 1001", "is ordered")
}

// @relation(REV-022, scope=function)
func TestAnswerStandsOnce(t *testing.T) {
	w := started(t, "")
	w.say("@digger help", "mole")
	w.fail["after WriteComment"] = &github.Error{Text: "the connection has ended"}
	w.poll()
	delete(w.fail, "after WriteComment")
	w.now = w.now.Add(retries[0])
	w.intake.WriteNotes(ctx)
	w.wrote("seen", "Commands, each at the beginning of a line:")

	w.say("@digger help", "mole")
	w.fail["before WriteComment"] = &github.Error{Status: 500}
	w.poll()
	for _, wait := range retries {
		w.now = w.now.Add(wait)
		w.intake.WriteNotes(ctx)
	}
	delete(w.fail, "before WriteComment")
	w.now = w.now.Add(24 * time.Hour)
	w.intake.WriteNotes(ctx)
	w.wrote("seen") // it has given up
}

func TestNothingIsWrittenWithoutAPermission(t *testing.T) {
	w := newWorld(t, "") // not in "publish"
	w.poll()
	w.files[".clawdigger.yml"] = "approve: {enabled: true}"
	w.push(1, "x")
	w.say("@digger review", "mole")
	w.poll()
	w.now = w.now.Add(time.Hour)
	w.review(0)
	w.poll()
	w.wrote()
	if len(w.given) != 0 {
		t.Error("approves without a permission to write")
	}
}

// Approvals -----------------------------------------------------------------

// desk has a pull request that was reviewed, in a repository with approvals.
func desk(t *testing.T, findings int) *world {
	t.Helper()
	w := newWorld(t, "publish: [a/b]\n")
	w.files[".clawdigger.yml"] = "approve: {enabled: true}"
	w.poll()
	w.push(1, "x")
	w.poll()
	w.now = w.now.Add(5 * time.Minute)
	w.review(findings)
	return w
}

// approved gives the commits with an approval after a look.
func (w *world) approved() []string {
	w.poll()
	found := []string{}
	for _, item := range w.given {
		if item.Stands {
			found = append(found, item.Commit)
		}
	}
	return found
}

func (w *world) is(want ...string) {
	w.t.Helper()
	if got := w.approved(); !slices.Equal(got, want) {
		w.t.Errorf("approved are %q instead of %q", got, want)
	}
}

// @relation(REV-012, REV-088, scope=function)
func TestApprovalWithoutFindings(t *testing.T) {
	w := desk(t, 0)
	w.is("x")
	w.is("x")
	if len(w.given) != 1 || !strings.HasPrefix(w.given[0].Text, approval.Mark+"\nNo finding is open") {
		t.Error(w.given)
	}
}

// @relation(REV-088, scope=function)
func TestEveryFindingAndConversationCounts(t *testing.T) {
	w := desk(t, 1)
	w.talks[77] = platform.Conversation{ID: "of a person"}
	w.is()
	w.talks[10] = platform.Conversation{ID: "T10", Closed: true}
	w.is()
	w.written(1, 1)
	w.is()
	w.talks[77] = platform.Conversation{ID: "of a person", Closed: true}
	w.is("x")
	w.talks[77] = platform.Conversation{ID: "of a person"}
	w.is()
	w.wrote("dismiss: The approval was taken back. There are open conversations.")
	w.talks[77] = platform.Conversation{ID: "of a person", Closed: true}
	w.is("x") // this service took it back itself, so it may give it again
}

// @relation(REV-011, scope=function)
func TestPushTakesTheApprovalBackBeforeAnythingElse(t *testing.T) {
	w := desk(t, 0)
	w.is("x")
	w.push(1, "y")
	w.fail["Group"] = &github.Error{Status: 502} // the rest of the look fails
	w.is()
	w.wrote("dismiss: The approval was taken back. There was a new push.")
	if !strings.HasPrefix(w.given[0].Text, approval.WithdrawnMark) {
		t.Error(w.given[0].Text)
	}
	delete(w.fail, "Group")
	w.is()
	w.now = w.now.Add(time.Hour)
	w.review(0)
	w.is("y")
}

func TestPersonDismissesAnApproval(t *testing.T) {
	w := desk(t, 0)
	w.is("x")
	w.given[0].Stands = false
	w.is()
	w.is()
	w.push(1, "y")
	w.poll()
	w.now = w.now.Add(time.Hour)
	w.review(0)
	w.is("y")
}

func TestInterruptedWithdrawal(t *testing.T) {
	for _, broken := range []string{"Dismiss", "RewriteReview"} {
		w := desk(t, 0)
		w.is("x")
		w.talks[77] = platform.Conversation{ID: "of a person"}
		w.fail[broken] = &github.Error{Status: 502}
		w.poll()
		delete(w.fail, broken)
		w.is()
		w.talks[77] = platform.Conversation{ID: "of a person", Closed: true}
		w.poll()
		w.is("x") // it does not look as if a person had dismissed it
	}
}

// The text was changed, but GitHub did not dismiss the approval. Then everything is fine again: an approval that says that
// it does not hold any more must not stay.
func TestHalfWithdrawnApprovalIsReplaced(t *testing.T) {
	w := desk(t, 0)
	w.is("x")
	w.talks[77] = platform.Conversation{ID: "of a person"}
	w.fail["Dismiss"] = &github.Error{Status: 502}
	w.poll()
	delete(w.fail, "Dismiss")
	w.talks[77] = platform.Conversation{ID: "of a person", Closed: true}
	w.is("x")
	for _, item := range w.given {
		if item.Stands && !strings.HasPrefix(item.Text, approval.Mark) {
			t.Error("stands with the text", item.Text)
		}
	}
}

func TestReviewUnderWayNeitherGivesNorTakes(t *testing.T) {
	w := desk(t, 0)
	w.is("x")
	w.say("@digger review", "mole")
	w.is("x")
	w.checks = map[string]string{"Tests": "failed"}
	w.is() // but something else can be wrong
	w.checks = map[string]string{"Tests": "passed"}
	w.is()
	w.review(0)
	w.is("x")
}

func TestUnreadableSettings(t *testing.T) {
	w := desk(t, 0)
	w.is("x")
	w.fail["File"] = &github.Error{Status: 502}
	w.now = w.now.Add(settingsAge)
	w.is("x") // the last ones count
	w.intake = New(w.intake.settings, w, w.store, func() time.Time { return w.now })
	w.is("x") // neither given nor taken without any settings
	w.push(1, "y")
	w.is()
	delete(w.fail, "File")
	w.files[".clawdigger.yml"] = "approve: {enabled: true, never: [x]}" // it may forbid it
	w.now = w.now.Add(time.Hour)
	w.review(0)
	w.is()
}

func TestApprovalIsSwitchedOff(t *testing.T) {
	for _, text := range []string{"", "approve: {enabled: false}", "enabled: false\napprove: {enabled: true}"} {
		w := desk(t, 0)
		w.files[".clawdigger.yml"] = text
		w.now = w.now.Add(settingsAge)
		w.is()
	}
	w := desk(t, 0)
	w.pause()
	w.is()
}

// @relation(REV-106, scope=function)
func TestSecondSettingsFileOnlyCountsWithoutTheFirst(t *testing.T) {
	w := started(t, "")
	w.files[".clawdigger/config.yml"] = "language: German"
	w.now = w.now.Add(settingsAge)
	if got := w.intake.lastRead(ctx, repo); got.Language != "German" {
		t.Error(got.Language)
	}
	w.files[".clawdigger.yml"] = "effort: high"
	w.now = w.now.Add(settingsAge)
	if got := w.intake.lastRead(ctx, repo); got.Language != "English" || got.Effort != "high" {
		t.Error(got.Language, got.Effort)
	}
}

func TestOneFailureDoesNotHoldUpTheOthers(t *testing.T) {
	w := desk(t, 0)
	w.is("x")
	for _, status := range []int{403, 502} {
		w.fail["CI"] = &github.Error{Status: status}
		w.is("x") // no answer is no reason to take it back
	}
	delete(w.fail, "CI")
	first := w.pulls[0]
	w.push(2, "other")
	w.pulls = []platform.Pull{w.pulls[1], first} // the newest first, as GitHub gives them
	w.fail["Approvals 2"] = &github.Error{Status: 502}
	w.talks[77] = platform.Conversation{ID: "of a person"}
	w.is()
}

func TestRunEnds(t *testing.T) {
	w := started(t, "")
	stopped, stop := context.WithCancel(ctx)
	ended := make(chan struct{})
	go func() { w.intake.Run(stopped); close(ended) }()
	stop()
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("does not end")
	}
	if !reflect.DeepEqual(w.take(), []string(nil)) {
		t.Error("wrote something")
	}
}

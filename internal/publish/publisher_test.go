package publish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/github"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/rights"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/texts"
)

const (
	url = "https://github.com"
	bot = "digger[bot]"
)

// board is a pull request on an invented platform.
type board struct {
	*testing.T
	*Publisher
	now      time.Time
	number   int64
	comments []platform.Post
	reviews  []platform.Post
	placed   []platform.Placed
	commits  []string
	closed   map[int64]string
	checks   []platform.Check
	visible  map[string][]int
	fail     map[string]error // by the name of the method, once
	stays    bool             // the failure
	calls    int64            // of the model for the next review
	guide    string           // that it has
	last     int64
	issues   []written
	drafts   []written
}

func (b *board) problem(name string) error {
	err := b.fail[name]
	if !b.stays {
		delete(b.fail, name)
	}
	return err
}

func (b *board) id() int64 { b.last++; return b.last }

func (b *board) Number(context.Context, string) (int64, error) { return b.number, b.problem("Number") }

func (b *board) OwnName(context.Context) (string, error) { return bot, nil }

func (b *board) Comments(context.Context, string, int) ([]platform.Post, error) {
	return slices.Clone(b.comments), b.problem("Comments")
}

func (b *board) Reviews(context.Context, string, int) ([]platform.Post, error) {
	return slices.Clone(b.reviews), nil
}

func (b *board) Remarks(context.Context, string, int) ([]platform.Placed, error) {
	return slices.Clone(b.placed), b.problem("Remarks")
}

func (b *board) Conversations(context.Context, string, int) (map[int64]platform.Conversation, error) {
	found := map[int64]platform.Conversation{}
	for _, one := range b.placed {
		by, closed := b.closed[one.ID]
		found[one.ID] = platform.Conversation{ID: fmt.Sprint(one.ID), Closed: closed, By: by}
	}
	return found, b.problem("Conversations")
}

func (b *board) CloseConversation(_ context.Context, _, conversation string) error {
	if err := b.problem("CloseConversation"); err != nil {
		return err
	}
	var id int64
	_, _ = fmt.Sscan(conversation, &id)
	b.closed[id] = bot
	return nil
}

func (b *board) VisibleLines(context.Context, string, string, string) (map[string][]int, error) {
	return b.visible, b.problem("VisibleLines")
}

func rewrite(posts []platform.Post, id int64, text string) {
	for i := range posts {
		if posts[i].ID == id {
			posts[i].Text = text
		}
	}
}

func (b *board) WriteComment(_ context.Context, _ string, _ int, text string, replaces int64) error {
	if err := b.problem("WriteComment"); err != nil {
		return err
	}
	if replaces == 0 {
		b.comments = append(b.comments, platform.Post{ID: b.id(), Author: bot, Text: text})
	}
	rewrite(b.comments, replaces, text)
	return nil
}

func (b *board) RewriteRemark(_ context.Context, _ string, remark int64, text string) error {
	for i := range b.placed {
		if b.placed[i].ID == remark {
			b.placed[i].Text = text
		}
	}
	return b.problem("RewriteRemark")
}

func (b *board) RewriteReview(_ context.Context, _ string, _ int, review int64, text string) error {
	if err := b.problem("RewriteReview"); err != nil {
		return err
	}
	rewrite(b.reviews, review, text)
	return nil
}

func (b *board) WriteFileRemark(_ context.Context, _ string, _ int, _ string, remark platform.Remark) error {
	if err := b.problem("WriteFileRemark"); err != nil {
		return err
	}
	b.placed = append(b.placed, platform.Placed{Post: platform.Post{ID: b.id(), Author: bot, Text: remark.Text}, Path: remark.Path})
	return nil
}

func (b *board) WriteReview(_ context.Context, _ string, _ int, commit, text string, remarks []platform.Remark) error {
	if err := b.problem("WriteReview"); err != nil {
		return err
	}
	b.commits = append(b.commits, commit)
	b.reviews = append(b.reviews, platform.Post{ID: b.id(), Author: bot, Text: text})
	for _, one := range remarks {
		b.placed = append(b.placed, platform.Placed{Post: platform.Post{ID: b.id(), Author: bot, Text: one.Text}, Path: one.Path, Line: one.Line})
	}
	return nil
}

func (b *board) ShowCheck(_ context.Context, _, _ string, _, run int64, address string, check platform.Check) (int64, error) {
	if err := b.problem("ShowCheck"); err != nil {
		return 0, err
	}
	check.Summary += " " + address
	b.checks = append(b.checks, check)
	return max(run, 7), nil
}

func begin(t *testing.T) *board {
	t.Helper()
	s, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	settings := config.Settings{URL: url, Repositories: []string{"a/b"}, Publish: []string{"a/b"}, WebAddress: "https://digger.example"}
	b := &board{T: t, calls: 2, guide: `{"summary":"It adds.","model":"claude-haiku-5-5"}`, now: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC), number: 1, closed: map[int64]string{}, visible: map[string][]int{"b.py": {1, 2}}, fail: map[string]error{}}
	b.Publisher = &Publisher{Settings: settings, Platform: b, Store: s, Repositories: rights.NewRepositories(settings, s), Now: func() time.Time { return b.now },
		Language: func(context.Context, string) string { return "English" }}
	return b
}

func (b *board) repository() int64 {
	b.Helper()
	id, _, err := b.Store.See(b.Context(), url, 1, "a/b", b.now)
	if err != nil {
		b.Fatal(err)
	}
	return id
}

func bug(title, path string, line int) Finding {
	one := 1
	return Finding{Kind: "defect", Rule: "COR-01", Severity: "high", Path: path, Line: line, Title: title, Text: "Text of " + title, Search: &one}
}

// reviewed adds a finished review.
func (b *board) reviewed(head string, findings []Finding, fixed ...Fixed) int64 {
	b.Helper()
	ctx := b.Context()
	if _, _, err := b.Store.Add(ctx, store.Order{Repository: b.repository(), Number: 5, Head: head, Target: "base", Ready: b.now}, b.now); err != nil {
		b.Fatal(err)
	}
	job, err := b.Store.Claim(ctx, b.now, time.Hour)
	if err != nil || job == nil {
		b.Fatal(job, err)
	}
	data, _ := json.Marshal(Review{Head: head, Model: "claude-sonnet-5-6", Findings: findings, Fixed: fixed, Usage: Usage{Calls: b.calls}})
	settings, _ := json.Marshal(Settings{Language: "English", Unknown: []config.Unknown{{Line: 3, Name: "approve.x"}}})
	if err := b.Store.KeepReview(ctx, job.Lease, store.Review{Base: "base", Findings: len(findings), Model: "m", Data: data, Text: "x", Settings: settings, Guide: b.guide}, true, b.now); err != nil {
		b.Fatal(err)
	}
	return job.Job
}

func (b *board) write() {
	b.Helper()
	if worked, err := b.Next(b.Context()); !worked || err != nil {
		b.Fatal(worked, err)
	}
}

// from gives a finding as the next review has it.
func from(found Finding, job int64, number int) Finding {
	found.Origin = &Origin{Job: job, Number: &number, Path: found.Path, Line: found.Line}
	return found
}

// @relation(REV-005, REV-007, REV-041, scope=function)
func TestWritesAndFollowsPushes(t *testing.T) {
	b := begin(t)
	one, two, far := bug("one", "b.py", 1), bug("two", "b.py", 2), bug("far", "b.py", 900)
	first := b.reviewed("aaa", []Finding{one, two, far})
	b.write()
	if len(b.comments) != 1 || len(b.reviews) != 1 || len(b.placed) != 3 || !strings.Contains(b.comments[0].Text, "line 3: `approve.x`") ||
		!strings.Contains(b.comments[0].Text, "**✗ Blocking findings: 3.**") || b.commits[0] != "aaa" {
		t.Fatalf("%+v %+v %+v", b.comments, b.reviews, b.placed)
	}
	if text := b.reviews[0].Text; strings.Contains(text, "Without a comment") || strings.Count(text, "#discussion_r") != 3 || strings.Contains(text, "Text of one") {
		t.Error("every finding has a comment, and the list links to it", text)
	}
	list, _, err := b.Store.LastList(t.Context(), b.repository(), 5)
	if err != nil || list == nil || list.Job != first || len(list.Conversations) != 3 {
		t.Errorf("%+v %v", list, err)
	}
	// The next push fixes one. A person has closed another one.
	b.closed[b.placed[2].ID] = "mole"
	b.reviewed("bbb", []Finding{from(two, first, 1), from(far, first, 2), bug("new", "b.py", 1)}, Fixed{from(one, first, 0), "guarded now"})
	b.write()
	if len(b.comments) != 1 || len(b.reviews) != 2 || len(b.placed) != 4 {
		t.Fatal(len(b.comments), len(b.reviews), len(b.placed))
	}
	if !strings.Contains(b.reviews[0].Text, "The list of findings is in the newest review.") || !strings.Contains(b.reviews[1].Text, "closed by `mole`") {
		t.Error(b.reviews)
	}
	at := slices.IndexFunc(b.placed, func(one platform.Placed) bool {
		return strings.Contains(one.Text, "Fixed with commit bbb: guarded now")
	})
	if at < 0 || b.closed[b.placed[at].ID] != bot || !strings.Contains(b.placed[at].Text, closedMark) {
		t.Error("the fixed one is not marked and closed", at, b.closed)
	}
	// A person opens it again. It stays open, and nothing is written twice.
	delete(b.closed, b.placed[at].ID)
	before := slices.Clone(b.placed)
	if err := b.Store.WriteAgain(t.Context(), first+1, 0, false, b.now); err != nil {
		t.Fatal(err)
	}
	b.write()
	if _, closed := b.closed[b.placed[at].ID]; closed || !reflect.DeepEqual(before, b.placed) || len(b.reviews) != 2 {
		t.Error("changes what a person has decided, or writes again")
	}
}

// @relation(REV-007, REV-046, scope=function)
func TestAfterAnInterruptionNothingStandsTwice(t *testing.T) {
	b := begin(t)
	first := b.reviewed("aaa", []Finding{bug("one", "b.py", 1), bug("far", "b.py", 900)})
	for _, name := range []string{"Number", "Comments", "WriteComment", "VisibleLines", "WriteFileRemark", "WriteReview"} {
		b.fail[name] = &github.Error{Status: 502}
		b.write()
		if posted, waiting, err := b.Store.LastList(t.Context(), b.repository(), 5); posted != nil || !waiting || err != nil {
			t.Error(name, posted, waiting, err)
		}
		if err := b.Store.WriteAgain(t.Context(), first, 0, false, b.now); err != nil { // without the long wait
			t.Fatal(err)
		}
	}
	b.write()
	if len(b.comments) != 1 || len(b.reviews) != 1 || len(b.placed) != 2 {
		t.Error(len(b.comments), len(b.reviews), len(b.placed))
	}
}

func TestGivesUpInTheEnd(t *testing.T) {
	b := begin(t)
	b.reviewed("aaa", nil)
	b.fail["Comments"], b.stays = &github.Error{Status: 502}, true
	for _, pause := range retries {
		b.write()
		b.now = b.now.Add(pause - time.Second)
		if worked, err := b.Next(t.Context()); worked || err != nil {
			t.Error("tries again too early", err)
		}
		b.now = b.now.Add(time.Second)
	}
	b.write()
	if worked, _ := b.Next(t.Context()); worked {
		t.Error("never gives up")
	}
}

func TestWhatThePlatformRefusesGoesIntoTheText(t *testing.T) {
	for name, want := range map[string]struct {
		commit string
		placed int
	}{"VisibleLines": {"", 0}, "WriteReview": {"", 1}, "WriteFileRemark": {"aaa", 1}} {
		b := begin(t)
		b.reviewed("aaa", []Finding{bug("one", "b.py", 1), bug("far", "b.py", 900)})
		b.fail[name] = &github.Error{Status: 422}
		b.write()
		if len(b.reviews) != 1 || b.commits[0] != want.commit || len(b.placed) != want.placed || !strings.Contains(b.reviews[0].Text, "Without a comment of its own") ||
			!strings.Contains(b.reviews[0].Text, "Text of far") == (name != "WriteReview") {
			t.Errorf("%s: %v %d %+v", name, b.commits, len(b.placed), b.reviews)
		}
	}
}

// @relation(REV-118, scope=function)
func TestWithoutTheRightToClose(t *testing.T) {
	b := begin(t)
	one := bug("one", "b.py", 1)
	first := b.reviewed("aaa", []Finding{one})
	b.write()
	b.reviewed("bbb", nil, Fixed{from(one, first, 0), ""})
	b.fail["CloseConversation"] = &github.Error{Status: 403}
	b.write()
	if text := b.placed[0].Text; !strings.HasPrefix(text, fixedMark) || strings.Contains(text, closedMark) || len(b.closed) != 0 {
		t.Error(text)
	}
	if !strings.Contains(b.reviews[0].Text, "No open findings") || len(b.reviews) != 1 {
		t.Error("the newest review shows the state of now, also if nothing new was found", b.reviews)
	}
}

func TestWhoGetsNothing(t *testing.T) {
	quiet := begin(t)
	quiet.reviewed("aaa", []Finding{bug("one", "b.py", 1)})
	quiet.Settings.Publish = nil
	quiet.Repositories = rights.NewRepositories(quiet.Settings, quiet.Store)
	quiet.write()
	other := begin(t)
	other.reviewed("aaa", []Finding{bug("one", "b.py", 1)})
	other.number = 42 // somebody has taken over the name
	other.write()
	older := begin(t)
	older.reviewed("aaa", []Finding{bug("one", "b.py", 1)})
	older.reviewed("bbb", nil)
	older.write()
	for name, b := range map[string]*board{"quiet": quiet, "another repository": other, "a newer review": older} {
		if len(b.comments)+len(b.reviews)+len(b.placed) != 0 {
			t.Error(name, b.comments, b.reviews)
		}
	}
}

func TestForeignTextIsNoneOfOurs(t *testing.T) {
	b := begin(t)
	mark := "<!-- clawdigger:finding:1-0 -->\n"
	b.comments = []platform.Post{{ID: 90, Author: "mole", Text: guideMark + "\nmine"}}
	b.reviews = []platform.Post{{ID: 91, Author: "mole", Text: reviewMark + "1 -->\nmine"}}
	b.placed = []platform.Placed{{Post: platform.Post{ID: 92, Author: "mole", Text: mark + "mine"}, Path: "b.py", Line: 1}}
	b.reviewed("aaa", []Finding{bug("one", "b.py", 1)})
	b.write()
	if b.comments[0].Text != guideMark+"\nmine" || b.reviews[0].Text != reviewMark+"1 -->\nmine" || b.placed[0].Text != mark+"mine" || len(b.comments) != 2 || len(b.reviews) != 2 || len(b.placed) != 2 {
		t.Error(b.comments, b.reviews, b.placed)
	}
}

// @relation(REV-044, REV-072, scope=function)
func TestChecks(t *testing.T) {
	b := begin(t)
	ctx := t.Context()
	id := b.repository()
	show := func() {
		t.Helper()
		b.checks = nil
		if err := b.ShowChecks(ctx, "a/b", id, false); err != nil {
			t.Fatal(err)
		}
	}
	show()
	if len(b.checks) != 0 {
		t.Error("an entry for nothing")
	}
	if _, _, err := b.Store.Add(ctx, store.Order{Repository: id, Number: 5, Head: "aaa", Ready: b.now.Add(5 * time.Minute)}, b.now); err != nil {
		t.Fatal(err)
	}
	show()
	if len(b.checks) != 1 || b.checks[0].Title != "The review starts in about 5 min" || !strings.Contains(b.checks[0].Summary, "`@digger review` starts it at once. https://digger.example/jobs/1") {
		t.Fatalf("%+v", b.checks)
	}
	show()
	if len(b.checks) != 0 {
		t.Error("the same entry is written again")
	}
	if err := b.Store.Pause(ctx, id, b.now); err != nil {
		t.Fatal(err)
	}
	show()
	if len(b.checks) != 1 || strings.Contains(b.checks[0].Summary, "starts it at once") || !strings.Contains(b.checks[0].Summary, url+"/a/b/pull/5") {
		t.Errorf("a command that is refused: %+v", b.checks)
	}
	b.now = b.now.Add(4 * time.Minute)
	b.fail["ShowCheck"] = &github.Error{Status: 403}
	show()
	show()
	if len(b.checks) != 0 {
		t.Error("asks again at once although the platform has refused")
	}
	b.now = b.now.Add(checksPause)
	b.fail["ShowCheck"] = errors.New("down")
	if err := b.ShowChecks(ctx, "a/b", id, false); err == nil {
		t.Error("a problem is silent")
	}
	show()
	if len(b.checks) != 1 {
		t.Error("no entry after the problem")
	}
}

func TestGuide(t *testing.T) {
	b := begin(t)
	has := func(want string) {
		t.Helper()
		b.write()
		if len(b.comments) != 1 || !strings.Contains(b.comments[0].Text, want) {
			t.Errorf("no %q in %+v", want, b.comments)
		}
	}
	b.calls, b.guide = 0, ""
	b.reviewed("aaa", nil)
	has("Only generated files or data are new.")
	b.calls, b.guide = 2, "null"
	b.reviewed("bbb", nil)
	has("There is no description, because the model gave no answer.")
	b.guide = `{"summary":"It adds.","model":"claude-haiku-5-5","dollars":5}`
	b.reviewed("ccc", nil)
	has("It adds.")
	b.calls, b.guide = 0, "" // only packages are new, so the description still fits
	job := b.reviewed("ddd", nil)
	has("It adds.")
	if text := b.comments[0].Text; strings.Contains(text, "haiku") || strings.Contains(text, "5.00 $") {
		t.Error("the guide of the earlier review is counted again", text)
	}
	// A person wants a new one. The result waits until it is there.
	ctx := t.Context()
	if err := b.Store.WriteAgain(ctx, job, 77, true, b.now); err != nil {
		t.Fatal(err)
	}
	if worked, err := b.Next(ctx); worked || err != nil {
		t.Error("written without the new guide", err)
	}
	order, err := b.Store.ClaimGuide(ctx, b.now, time.Hour)
	if err != nil || order == nil || order.Head != "ddd" || order.Base != "base" {
		t.Fatal(order, err)
	}
	if again, err := b.Store.ClaimGuide(ctx, b.now, time.Hour); again != nil || err != nil {
		t.Error("two ask for the same guide", again, err)
	}
	if err := b.Store.FinishGuide(ctx, order.Lease, `{"summary":"Anew."}`); err != nil {
		t.Fatal(err)
	}
	has("Anew.")
	if err := b.Store.FinishGuide(ctx, order.Lease, `{"summary":"Late."}`); !errors.Is(err, store.ErrLeaseLost) {
		t.Error(err)
	}
}

func TestThirdReviewAfterAFixedFinding(t *testing.T) {
	b := begin(t)
	one := bug("one", "b.py", 1)
	first := b.reviewed("aaa", []Finding{one})
	b.write()
	b.reviewed("bbb", nil, Fixed{from(one, first, 0), "guarded"})
	b.write()
	b.reviewed("ccc", []Finding{bug("new", "b.py", 2)})
	b.write()
	if len(b.reviews) != 2 || !strings.Contains(b.reviews[1].Text, "Fixed with commit bbb: guarded") || !strings.Contains(b.reviews[1].Text, "1 open (1 new), 1 done") {
		t.Errorf("%d %+v", len(b.reviews), b.reviews)
	}
}

// A is pushed, B replaces it before its review, and then somebody pushes A again.
func TestReviewOfACommitThatComesBack(t *testing.T) {
	b := begin(t)
	add := func(head string) {
		t.Helper()
		if _, _, err := b.Store.Add(t.Context(), store.Order{Repository: b.repository(), Number: 5, Head: head, Target: "base", Ready: b.now}, b.now); err != nil {
			t.Fatal(err)
		}
	}
	add("aaa")
	two := bug("two", "b.py", 2)
	second := b.reviewed("bbb", []Finding{two})
	b.write()
	again := b.reviewed("aaa", []Finding{from(two, second, 0), bug("one", "b.py", 1)})
	b.write()
	if again > second || len(b.reviews) != 2 || !strings.Contains(b.reviews[1].Text, "2 open (1 new)") || !strings.Contains(b.reviews[1].Text, "Commit aaa") {
		t.Errorf("%d %d %+v", second, again, b.reviews)
	}
	b.reviewed("ccc", []Finding{from(two, second, 0)})
	b.write()
	if len(b.reviews) != 2 || !strings.Contains(b.reviews[1].Text, "1 open, 0 done") {
		t.Errorf("counts what stands there as new: %+v", b.reviews)
	}
}

func TestProblemOfTheDatabaseIsNoDecision(t *testing.T) {
	b := begin(t)
	b.reviewed("aaa", nil)
	broken := begin(t)
	_ = broken.Store.Close()
	b.Settings.Repositories = nil
	b.Repositories = rights.NewRepositories(b.Settings, broken.Store)
	if _, err := b.Next(t.Context()); err == nil {
		t.Error("a problem is silent")
	}
	if post, err := b.Store.NextPost(t.Context(), url, b.now); post == nil || err != nil {
		t.Error("the review is given up", err)
	}
}

func TestGuideOfAReviewWithoutTheModel(t *testing.T) {
	b := begin(t)
	ctx := t.Context()
	has := func(want string) {
		t.Helper()
		b.write()
		if len(b.comments) != 1 || !strings.Contains(b.comments[0].Text, want) {
			t.Errorf("no %q in %+v", want, b.comments)
		}
	}
	b.reviewed("aaa", nil)
	has("It adds.")
	b.calls, b.guide = 0, ""
	job := b.reviewed("bbb", nil)
	has("It adds.")
	// A list is written anew, and nobody asks the model for it.
	if err := b.Store.WriteAgain(ctx, job, 77, false, b.now); err != nil {
		t.Fatal(err)
	}
	if order, err := b.Store.ClaimGuide(ctx, b.now, time.Hour); order != nil || err != nil {
		t.Error("the model is asked about packages", order, err)
	}
	has("It adds.")
	// Somebody wants a new one, and the model gives no answer.
	if err := b.Store.WriteAgain(ctx, job, 78, true, b.now); err != nil {
		t.Fatal(err)
	}
	order, err := b.Store.ClaimGuide(ctx, b.now, time.Hour)
	if err != nil || order == nil {
		t.Fatal(order, err)
	}
	if err := b.Store.RetryGuide(ctx, order.Lease, b.now, false); err != nil {
		t.Fatal(err)
	}
	if order, err = b.Store.ClaimGuide(ctx, b.now, time.Hour); err != nil || order == nil || order.Attempts != 0 {
		t.Fatal("the end of the service counts as a failure", order, err)
	}
	if err := b.Store.FinishGuide(ctx, order.Lease, ""); err != nil {
		t.Fatal(err)
	}
	has("It adds.")
	// The code has changed since, and there is no description of that.
	b.calls, b.guide = 2, "null"
	b.reviewed("ccc", nil)
	has("There is no description")
	b.calls, b.guide = 0, ""
	b.reviewed("ddd", nil)
	has("Only generated files or data are new.")
}

// @relation(REV-042, REV-046, scope=function)
func TestListOfFindings(t *testing.T) {
	b := begin(t)
	first := b.reviewed("aaa", []Finding{bug("shown", "b.py", 1), bug("hidden", "b.py", 900), bug("elsewhere", "c.py", 7)})
	b.write()
	// Every finding in a changed file has a conversation, and the one on a line that the platform does not show says where it is.
	if len(b.placed) != 2 || b.placed[0].Line+b.placed[1].Line != 1 {
		t.Fatalf("%+v", b.placed)
	}
	far := b.placed[slices.IndexFunc(b.placed, func(one platform.Placed) bool { return one.Line == 0 })]
	if far.Path != "b.py" || !strings.Contains(far.Text, "[line 900]("+url+"/a/b/blob/aaa/b.py#L900)") || !strings.Contains(far.Text, "Text of hidden") {
		t.Errorf("%+v", far)
	}
	open, folded := "<details open><summary>", "<details><summary>"
	list := b.reviews[0].Text
	before, alone, _ := strings.Cut(list, "#### Without a comment of its own")
	if !strings.Contains(alone, "`c.py`, line 7") || !strings.Contains(alone, "Text of elsewhere") || strings.Contains(alone, "Text of hidden") || strings.Contains(alone, "Text of shown") {
		t.Error("another finding stands only in the text", alone)
	}
	for title, id := range map[string]int64{"shown": b.placed[0].ID + b.placed[1].ID - far.ID, "hidden": far.ID} {
		if line := fmt.Sprintf(`alt="high" height="20" align="top"> [%s](%s/a/b/pull/5#discussion_r%d) · new`, title, url, id); !strings.Contains(before, line) {
			t.Errorf("no %q in %s", line, before)
		}
	}
	if !strings.Contains(before, "### "+resultSigns[Recommended]+" "+Recommended) || !strings.Contains(before, open+"<b>Open findings: 3</b>") || strings.Contains(before, folded) {
		t.Error("the result or the open list is missing", before)
	}
	for _, one := range b.placed {
		if !strings.Contains(one.Text, open) {
			t.Error("an open finding is folded", one.Text)
		}
	}
	b.reviewed("bbb", nil, Fixed{from(bug("shown", "b.py", 1), first, 0), "guarded"}, Fixed{from(bug("hidden", "b.py", 900), first, 1), ""}, Fixed{from(bug("elsewhere", "c.py", 7), first, 2), ""})
	b.write()
	if text := b.reviews[0].Text; !strings.Contains(text, NoneOpen) || !strings.Contains(text, folded+"<b>Done: 3</b>") || strings.Contains(text, open) {
		t.Error(text)
	}
	for _, one := range b.placed {
		if !strings.Contains(one.Text, folded) || strings.Contains(one.Text, open) {
			t.Error("a fixed finding is unfolded", one.Text)
		}
	}
}

// @relation(REV-101, scope=function)
func TestRemarkNamesItsPrinciple(t *testing.T) {
	b := begin(t)
	remark := func(title string, line int) Finding {
		return Finding{Kind: "clean_code", Rule: "CC-RED-01", Severity: "none", Path: "b.py", Line: line, Title: title, Text: "x"}
	}
	b.reviewed("aaa", []Finding{remark("Twice", 1)})
	b.write()
	const page = home + "/blob/main/docs/clean-code.md#dry"
	if text := b.placed[0].Text; !strings.Contains(text, `<b><a href="`+page+`">DRY</a>:</b> <b>Twice</b>`) {
		t.Error(text)
	}
	if text := b.reviews[0].Text; !strings.Contains(text, "[DRY]("+page+"): [Twice](") {
		t.Error(text)
	}
	issue := wholeIssue(&Review{Findings: []Finding{remark("Thrice", 2)}}, "M", nil, url+"/a/b", texts.New("German", nil))
	if !strings.Contains(issue, `<b><a href="`+home+`/blob/main/docs/clean-code_de.md#dry">DRY</a>:</b> <b>Thrice</b>`) {
		t.Error(issue)
	}
}

// @relation(REV-014, scope=function)
func TestCostStandsInTheComment(t *testing.T) {
	b := begin(t)
	if _, _, err := b.Store.Add(t.Context(), store.Order{Repository: b.repository(), Number: 5, Head: "aaa", Target: "base", Ready: b.now}, b.now); err != nil {
		t.Fatal(err)
	}
	job, err := b.Store.Claim(t.Context(), b.now, time.Hour)
	if err != nil || job == nil {
		t.Fatal(job, err)
	}
	data, _ := json.Marshal(Review{Head: "aaa", Model: "claude-sonnet-5-6", Lines: 1234, Cost: 1.25, Usage: Usage{Input: 1000, CacheWrite: 200, CacheRead: 34_000, Output: 5678, Calls: 4}})
	guide := `{"summary":"x","model":"claude-haiku-5-5","dollars":0.25,"usage":{"input":800,"output":22,"calls":1}}`
	if err := b.Store.KeepReview(t.Context(), job.Lease, store.Review{Base: "base", Data: data, Settings: []byte("{}"), Guide: guide}, true, b.now); err != nil {
		t.Fatal(err)
	}
	b.write()
	if want := "Commit aaa, 1,234 reviewed lines, 1.50 $, 36,000 input tokens (34,000 from the cache), 5,700 output tokens, model `claude-sonnet-5-6`, `claude-haiku-5-5`."; !strings.Contains(b.comments[0].Text, want) {
		t.Error(b.comments[0].Text)
	}
}

// @relation(REV-054, scope=function)
func TestListFollowsTheConversations(t *testing.T) {
	b := begin(t)
	if _, _, err := b.Store.Add(t.Context(), store.Order{Repository: b.repository(), Number: 5, Head: "aaa", Target: "base", Ready: b.now}, b.now); err != nil {
		t.Fatal(err)
	}
	if err := b.ShowChecks(t.Context(), "a/b", b.repository(), false); err != nil || len(b.checks) != 1 {
		t.Fatal(b.checks, err)
	}
	job := b.reviewed("aaa", []Finding{bug("one", "b.py", 1)})
	shown := func(state, list, conclusion, title string) {
		t.Helper()
		b.write()
		if text := b.reviews[0].Text; len(b.reviews) != 1 || !strings.Contains(text, state) || !strings.Contains(text, list) {
			t.Errorf("no %q and %q in %s", state, list, text)
		}
		b.checks = nil
		if err := b.ShowChecks(t.Context(), "a/b", b.repository(), false); err != nil || len(b.checks) != 1 || b.checks[0].Conclusion != conclusion || b.checks[0].Title != title {
			t.Errorf("%+v %v instead of %s, %s", b.checks, err, conclusion, title)
		}
		if err := b.Store.WriteAgain(t.Context(), job, 0, false, b.now); err != nil {
			t.Fatal(err)
		}
	}
	shown(Recommended, "Open findings: 1", "neutral", Recommended)
	b.closed[b.placed[0].ID] = "mole"
	shown(NoneOpen, "closed by `mole`", "success", NoneOpen)
	delete(b.closed, b.placed[0].ID)
	shown(Recommended, "Open findings: 1", "neutral", Recommended)
}

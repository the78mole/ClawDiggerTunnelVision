package publish

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/github"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
)

// written is an issue or a private draft.
type written struct{ title, text, mark, severity string }

func (b *board) WriteIssue(_ context.Context, _, title, text, mark string, number int) (int, error) {
	if err := b.problem("WriteIssue"); err != nil {
		return 0, err
	}
	if number == 0 {
		b.issues = append(b.issues, written{})
		number = len(b.issues)
	}
	b.issues[number-1] = written{title: title, text: text, mark: mark}
	return number, nil
}

func (b *board) WriteAdvisory(_ context.Context, _, title, text, mark, severity string) (string, error) {
	if err := b.problem("WriteAdvisory"); err != nil {
		return "", err
	}
	b.drafts = append(b.drafts, written{title, text, mark, severity})
	return fmt.Sprintf("https://github.com/a/b/security/advisories/%d", len(b.drafts)), nil
}

func hole(title string, line int) Finding {
	found := bug(title, "a.py", line)
	found.Security = true
	return found
}

// whole repository whose review has these findings. Of its two parts, only the first one is reviewed. With goesOn, it goes on
// with the last one.
func (b *board) whole(goesOn bool, findings ...Finding) int64 {
	b.Helper()
	ctx := b.Context()
	price := func(string, int) (store.Money, error) { return 1, nil }
	var job int64
	var err error
	if goesOn {
		job, err = b.Store.ContinueWhole(ctx, b.repository(), price, b.now)
	} else {
		job, err = b.Store.Estimate(ctx, store.Order{Repository: b.repository(), Head: "abcdef0123456789"}, b.now)
	}
	if err != nil {
		b.Fatal(err)
	}
	claim := func() *store.Job {
		held, err := b.Store.Claim(ctx, b.now, time.Hour)
		if err != nil || held == nil || held.Job != job {
			b.Fatal(held, err)
		}
		return held
	}
	if !goesOn {
		parts := []store.Part{{Lines: 1, Files: []string{"a.py"}}, {Lines: 1, Files: []string{"b.py"}}, {Lines: 1, Files: []string{"c.py"}}}
		if err := b.Store.Offer(ctx, claim().Lease, "m", parts, nil); err != nil {
			b.Fatal(err)
		}
	}
	if err := b.Store.StartWhole(ctx, job, store.Start{At: b.now}, nil, b.now); err != nil {
		b.Fatal(err)
	}
	held := claim()
	limits := store.Limits{FiveHours: store.Limit{Amount: store.Dollar}, Week: store.Limit{Amount: store.Dollar}, Month: store.Limit{Amount: store.Dollar}, MonthStartsOn: 1}
	if verdict, err := b.Store.BeginPart(ctx, held.Lease, 1, 0, limits, b.now); err != nil || !verdict.Start {
		b.Fatal(verdict, err)
	}
	if err := b.Store.KeepPart(ctx, held.Lease, 1, []byte("{}"), 0); err != nil {
		b.Fatal(err)
	}
	if err := b.Store.LeaveAllParts(ctx, held.Lease, store.Stopped); err != nil {
		b.Fatal(err)
	}
	review := Review{Head: "abcdef0123456789", Findings: findings}
	review.Parts.Done, review.Parts.Total = 1, 3
	data, err := json.Marshal(review)
	if err != nil {
		b.Fatal(err)
	}
	if err := b.Store.KeepReview(ctx, held.Lease, store.Review{Data: data, Text: "x", Model: "m", Settings: []byte(`{"language":"English"}`)}, true, b.now); err != nil {
		b.Fatal(err)
	}
	return job
}

// @relation(REV-053, REV-121, scope=function)
func TestWholeRepositoryIsWritten(t *testing.T) {
	b := begin(t)
	b.fail = map[string]error{"WriteIssue": &github.Error{Status: 502}} // after the draft was written
	b.whole(false, bug("harmless", "a.py", 1), hole("the secret", 2))
	if worked, err := b.Next(t.Context()); !worked || err != nil {
		t.Fatal(err)
	}
	b.now = b.now.Add(retries[0])
	b.write()
	if len(b.issues) != 1 || len(b.drafts) != 1 {
		t.Fatalf("%+v %+v", b.issues, b.drafts)
	}
	issue, draft := b.issues[0], b.drafts[0]
	if !strings.Contains(issue.text, "harmless") || strings.Contains(issue.text, "the secret") || !strings.Contains(issue.text, "advisories/1") ||
		!strings.Contains(issue.text, "Only 1 of 3 parts") || !strings.HasPrefix(issue.text, issue.mark) || !strings.Contains(issue.title, "abcdef") {
		t.Errorf("%+v", issue)
	}
	if !strings.Contains(draft.text, "the secret") || strings.Contains(draft.text, "harmless") || draft.severity == "" || draft.mark != issue.mark {
		t.Errorf("%+v", draft)
	}
	if len(b.comments)+len(b.reviews) != 0 {
		t.Error("it stands in a pull request")
	}
}

// @relation(REV-103, REV-121, scope=function)
func TestContinuedReviewWritesTheSameIssue(t *testing.T) {
	b := begin(t)
	b.whole(false, hole("old", 2))
	b.write()
	b.whole(true, hole("old", 2), bug("harmless", "b.py", 1)) // nothing new is confidential
	b.write()
	b.whole(true, hole("old", 2), bug("harmless", "b.py", 1), hole("fresh", 3))
	b.write()
	if len(b.issues) != 1 || len(b.drafts) != 2 {
		t.Fatalf("%+v %+v", b.issues, b.drafts)
	}
	if text := b.drafts[1].text; !strings.Contains(text, "fresh") || strings.Contains(text, "old") || b.drafts[1].mark == b.drafts[0].mark {
		t.Error(text)
	}
	if text := b.issues[0].text; !strings.Contains(text, "advisories/1") || !strings.Contains(text, "advisories/2") || b.issues[0].mark != b.drafts[0].mark {
		t.Error(text)
	}
}

// @relation(REV-053, scope=function)
func TestRefusedDraftStaysOnTheWebPage(t *testing.T) {
	b := begin(t)
	b.fail = map[string]error{"WriteAdvisory": &github.Error{Status: 403, Text: "no right"}}
	job := b.whole(false, hole("the secret", 2))
	b.write()
	results, err := b.Store.WholeResults(t.Context(), job)
	if err != nil || len(results) != 1 || results[0].Refused == "" || results[0].Advisory != "" || results[0].Issue != 1 {
		t.Errorf("%+v %v", results, err)
	}
	if text := b.issues[0].text; strings.Contains(text, "the secret") || !strings.Contains(text, "only stand on the web page") {
		t.Error(text)
	}
	// A problem that can pass holds back the issue, which would say the wrong thing.
	b = begin(t)
	b.fail = map[string]error{"WriteAdvisory": &github.Error{Status: 429}}
	b.whole(false, hole("the secret", 2))
	if worked, err := b.Next(t.Context()); !worked || err != nil || len(b.issues) != 0 {
		t.Error(worked, err, b.issues)
	}
	// Somebody else has the name.
	b = begin(t)
	b.whole(false, hole("the secret", 2))
	b.number++
	if worked, err := b.Next(t.Context()); !worked || err != nil || len(b.issues)+len(b.drafts) != 0 {
		t.Error("the findings reach somebody else", worked, err)
	}
}

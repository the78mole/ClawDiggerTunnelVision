package publish

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/openssf"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/texts"
)

// cases were written by the last version in Python. They are fixed examples now and must not change.
func cases[T any](t *testing.T, name string, least int) (found []T) {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &found); err != nil || len(found) < least {
		t.Fatal(err, len(found))
	}
	return found
}

// kept is a text as the cases have it: a long one as a hash.
func kept(text string) string {
	if length := utf8.RuneCountInString(text); length > 300 {
		sum := sha256.Sum256([]byte(text))
		return fmt.Sprint(length, " ", hex.EncodeToString(sum[:]))
	}
	return text
}

func TestSafeAsRecorded(t *testing.T) {
	for i, one := range cases[struct {
		Times                              int
		Text, Safe, Line, Cell, Code, HTML string
	}](t, "safe", 200) {
		text := strings.Repeat(one.Text, one.Times)
		for _, pair := range [][3]string{{"safe", one.Safe, safe(text)}, {"line", one.Line, line(text)}, {"cell", one.Cell, cell(text)}, {"code", one.Code, asCode(text)}, {"html", one.HTML, asHTML(text)}} {
			if kept(pair[2]) != pair[1] {
				t.Errorf("%d %s of %.60q:\n got %.300q\nwant %.300q", i, pair[0], text, pair[2], pair[1])
			}
		}
	}
}

type recorded struct {
	Language   string
	Known      map[string]string
	Job        int64
	Written    int64
	Times      int
	Review     Review
	Described  *Described
	Earlier    [][2]json.RawMessage
	Placed     []platform.Placed
	Talks      map[int64]platform.Conversation
	Visible    map[string][]int
	Overruled  string
	Unknown    [][2]any
	Guide      string
	Overview   string
	Remarks    [][3]any
	Files      [][3]any
	Texts      []string
	States     [][3]any
	Result     [2]any
	Replaced   string
	Title      string
	Issue      []string
	Advisory   [2]string
	Confidence []bool `json:"confidential"`
}

func TestReviewsAsRecorded(t *testing.T) {
	const pull, repository = "https://github.com/a/b/pull/5", "https://github.com/a/b"
	for i, one := range cases[recorded](t, "reviews", 30) {
		say, review := texts.New(one.Language, one.Known), one.Review
		review.Findings = nil
		for range one.Times {
			review.Findings = append(review.Findings, one.Review.Findings...)
		}
		var earlier []EarlierFix
		for _, pair := range one.Earlier {
			var fix EarlierFix
			if json.Unmarshal(pair[0], &fix.Commit) != nil || json.Unmarshal(pair[1], &fix.Fixed) != nil {
				t.Fatal(pair)
			}
			earlier = append(earlier, fix)
		}
		var unknown []config.Unknown
		for _, pair := range one.Unknown {
			unknown = append(unknown, config.Unknown{Line: int(pair[0].(float64)), Name: pair[1].(string)})
		}
		same := func(what, got, want string) {
			t.Helper()
			if kept(got) != want {
				t.Errorf("%d %s:\n got %.1500q\nwant %.700q", i, what, got, want)
			}
		}
		var standing []int64
		for job := range one.Written {
			standing = append(standing, job+1)
		}
		found := entries(&review, one.Job, earlier, one.Placed, one.Talks, standing)
		for j, entry := range found[:min(len(found), 12)] {
			id := 0.0
			if entry.remark != nil {
				id = float64(entry.remark.ID)
			}
			if got := [3]any{entry.state, id, entry.by}; got != one.States[j] {
				t.Errorf("%d entry %d: %v instead of %v", i, j, got, one.States[j])
			}
			same("text", remarkText(entry, say, false), one.Texts[2*j])
			same("closed text", remarkText(entry, say, true), one.Texts[2*j+1])
		}
		remarks := func(what string, got []platform.Remark, want [][3]any) {
			t.Helper()
			if len(got) != len(want) {
				t.Errorf("%d %s: %d instead of %d", i, what, len(got), len(want))
				return
			}
			for j, remark := range got {
				if pair := [3]any{remark.Path, float64(remark.Line), kept(remark.Text)}; pair != want[j] {
					t.Errorf("%d %s: %q instead of %q", i, what, pair, want[j])
				}
			}
		}
		writing := newRemarks(&review, one.Job, one.Visible, found, standing, say)
		remarks("remarks", writing, one.Remarks)
		remarks("files", fileRemarks(&review, one.Job, one.Visible, found, standing, repository, say), one.Files)
		same("guide", guide(&review, one.Described, say, found, one.Overruled, unknown), one.Guide)
		same("overview", overview(&review, found, pull, say, writing), one.Overview)
		same("replaced", replaced(pull, say), one.Replaced)
		if text, pending := result(found); [2]any{text, float64(pending)} != one.Result {
			t.Errorf("%d result: %s %d instead of %v", i, text, pending, one.Result)
		}
		same("title", wholeTitle(&review, say), one.Title)
		for j, links := range [][]string{nil, {"https://a"}, {"https://a", "https://b"}} {
			same("issue", wholeIssue(&review, "M", links, repository, say), one.Issue[j])
		}
		text, severity := wholeAdvisory(&review, "M", repository, say)
		same("advisory", text, one.Advisory[0])
		same("severity", severity, one.Advisory[1])
		for j, want := range one.Confidence {
			if review.Findings[j].Confidential() != want {
				t.Errorf("%d: %+v is confidential: %v", i, review.Findings[j], !want)
			}
		}
	}
}

func TestChecksAsRecorded(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	for i, one := range cases[struct {
		Language string
		Known    map[string]string
		Row      struct {
			State, Reason, Post, Verdict, Progress string
			Pending, Attempts                      int
			Ready                                  float64 `json:"ready_at"`
		}
		Command string
		Check   *platform.Check
	}](t, "checks", 100) {
		job := store.Shown{State: one.Row.State, Reason: one.Row.Reason, Attempts: one.Row.Attempts, Ready: now.Add(time.Duration(one.Row.Ready) * time.Second),
			Progress: one.Row.Progress, Post: one.Row.Post, Verdict: one.Row.Verdict, Pending: one.Row.Pending}
		if job.Post == "off" {
			job.Post = "skipped"
		}
		if got := check(job, texts.New(one.Language, one.Known), now, one.Command); !reflect.DeepEqual(got, one.Check) {
			t.Errorf("%d %+v:\n got %+v\nwant %+v", i, one.Row, got, one.Check)
		}
	}
}

// @relation(REV-055, REV-089, scope=function)
func TestWaitingReviewSaysHowLong(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	const start = "`@digger review`"
	for _, one := range []struct {
		ready       time.Duration
		reason      string
		attempts    int
		title, text string
	}{
		{5 * time.Minute, "", 0, "The review starts in about 5 min", "It starts by itself."}, {time.Second, "", 0, "The review starts in about 1 min", "It starts by itself."},
		{11 * time.Minute, "", 0, "The review starts in about 15 min", "It starts by itself."}, {5 * time.Hour, store.LimitMark + "0.10 $ are left", 0, "Next attempt in about 5 h", "0.10 $ are left"},
		{2 * time.Minute, "secret", 1, "Next attempt in about 2 min", "An attempt failed. The next one starts by itself."},
		{0, "", 0, "The review has been waiting for 1 min", "It starts by itself."}, {-7 * time.Minute, "", 0, "The review has been waiting for 7 min", "It starts by itself."},
		{-26 * time.Hour, "", 0, "The review has been waiting for 26 h", "It starts by itself."},
		{5 * time.Minute, store.Conflict, 0, "The review waits until the merge conflict is resolved", "Then it starts by itself."},
		{-time.Minute, store.Conflict, 1, "The review waits until the merge conflict is resolved", "Then it starts by itself."},
	} {
		got := check(store.Shown{State: "waiting", Ready: now.Add(one.ready), Reason: one.reason, Attempts: one.attempts}, texts.New("English", nil), now, "@digger review")
		if want := (platform.Check{Status: "queued", Title: one.title, Summary: one.text + " " + start + " starts it at once."}); *got != want {
			t.Errorf("%+v instead of %+v", *got, want)
		}
	}
}

// @relation(REV-056, scope=function)
func TestProgressOfARunningReview(t *testing.T) {
	const steps = `"steps":["Static analysers","Counter-check","Write the guide and the result"]`
	show := func(state, progress string) *platform.Check {
		return check(store.Shown{State: state, Post: map[string]string{"done": "waiting"}[state], Progress: "{" + steps + "," + progress + "}"}, texts.New("English", nil), time.Now(), "")
	}
	const end = "The result comes into the pull request."
	for _, one := range []struct{ state, progress, title, summary string }{
		{"running", `"done":0,"found":[],"dropped":[],"decided":false`, "Step 1 of 3: Static analysers", "- ▶️ **Static analysers**\n- ▫️ Counter-check\n- ▫️ Write the guide and the result\n\n"},
		{"running", `"done":1,"found":["Real @all","Wrong"],"dropped":[],"decided":false`, "Step 2 of 3: Counter-check",
			"- ✅ Static analysers\n- ▶️ **Counter-check**\n- ▫️ Write the guide and the result\n\n**Candidates so far, before the counter-check: 2**\n\n- Real @\u200ball\n- Wrong\n\n"},
		{"done", `"done":2,"found":["Real"],"dropped":["Wrong"],"decided":true`, "Step 3 of 3: Write the guide and the result",
			"- ✅ Static analysers\n- ✅ Counter-check\n- ▶️ **Write the guide and the result**\n\n**Candidates: 2, dropped: 1**\n\n- Real\n- ~~Wrong~~ · dropped\n\n"},
	} {
		if got, want := show(one.state, one.progress), (platform.Check{Status: "in_progress", Title: one.title, Summary: one.summary + end}); *got != want {
			t.Errorf("%+v\ninstead of\n%+v", *got, want)
		}
	}
}

// @relation(REV-112, scope=function)
func TestCheckNamesTheFaultyLine(t *testing.T) {
	got := check(store.Shown{State: "refused", Reason: ".clawdigger.yml, line 2: expected true or false"}, texts.New("English", nil), time.Now(), "")
	if want := (platform.Check{Status: "completed", Conclusion: "neutral", Title: "No review", Summary: ".clawdigger.yml, line 2: expected true or false"}); *got != want {
		t.Errorf("%+v", *got)
	}
}

// @relation(REV-135, scope=function)
func TestCriteriaStandInTheIssue(t *testing.T) {
	review := &Review{Criteria: []Criterion{{Name: "license", State: "met", Files: []string{"LICENSE"}}, {Name: "fuzzing", State: "missing", Note: "fuzzing"}, {Name: "branches", State: "unknown", Note: "branches"}}}
	text := wholeIssue(review, "M", nil, "https://github.com/a/b", texts.New("English", nil))
	for name, sign := range map[string]string{"license": "✅ " + openssf.States["met"] + " | `LICENSE` |", "fuzzing": "❌ " + openssf.States["missing"] + " | " + openssf.Notes["fuzzing"],
		"branches": "❔ " + openssf.States["unknown"] + " | " + openssf.Notes["branches"]} {
		if row := "| " + openssf.Names[name] + " | " + sign; !strings.Contains(text, row) {
			t.Errorf("no %q in %s", row, text)
		}
	}
	if _, pending := result(entries(review, 1, nil, nil, nil, nil)); pending != 0 || !strings.Contains(text, "Findings: 0. Clean code remarks: 0.") {
		t.Error("a criterion counts as a finding", text)
	}
}

// effects are signs with an effect on GitHub: HTML, links, mentions and references.
var effects = regexp.MustCompile(`[<>\[\]\\]|@\w|(?:^|[^&])#\w`)

// @relation(DEL-007, scope=function)
func FuzzSafe(f *testing.F) {
	for _, text := range []string{"@mole fixes #12 <img src=x onerror=y> [a](http://b) ![c](d)", "a ``` b\n``` <b>", "`@a` @b\r\n\\# x", "\u200b@\u200bx &#64;y"} {
		f.Add(text)
	}
	f.Fuzz(func(t *testing.T, text string) {
		found := safe(text)
		// Code keeps its signs, so this only holds without it. "&#91;" is a sign without an effect.
		if !strings.Contains(text, "`") && effects.MatchString(found) {
			t.Errorf("%q has an effect in %q", effects.FindString(found), found)
		}
		if !utf8.ValidString(found) {
			t.Error("no text")
		}
	})
}

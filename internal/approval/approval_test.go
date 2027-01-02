package approval

// @relation(REV-011, REV-088, REV-129, scope=file)

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
)

func load(t *testing.T, name string, to any) {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, to); err != nil {
		t.Fatal(err)
	}
}

// situation is a case of testdata. The last version in Python wrote them down. They are fixed examples now and must not change.
type situation struct {
	Review   *Review
	Talks    []string
	Base     string `json:"merge_base"`
	Files    []string
	Checks   map[string]string
	Only     bool `json:"only_people"`
	Fork     bool
	Draft    bool
	Author   string
	Decision Decision
	Asked    []string

	got    []string
	broken string
}

func (s *situation) ask(what string) error {
	s.got = append(s.got, what)
	if s.broken == what {
		return errors.New("down")
	}
	return nil
}

func (*situation) OwnName(context.Context) (string, error) { return "digger[bot]", nil }

func (s *situation) Conversations(context.Context, string, int) (map[int64]platform.Conversation, error) {
	found := map[int64]platform.Conversation{}
	for i, state := range s.Talks {
		found[int64(i)] = platform.Conversation{Closed: state == "closed"}
	}
	return found, s.ask("conversations")
}

func (s *situation) MergeBase(context.Context, string, string, string) (string, error) {
	return s.Base, s.ask("merge_base")
}

func (s *situation) ChangedFiles(context.Context, string, int) ([]string, error) {
	return s.Files, s.ask("changed_files")
}

func (s *situation) CI(context.Context, string, string) (map[string]string, error) {
	return s.Checks, s.ask("ci")
}

func (s *situation) decide() (Decision, error) {
	pull := platform.Pull{Number: 3, Head: "h1", BaseBranch: "main", Fork: s.Fork, Draft: s.Draft, Author: s.Author}
	return Decide(context.Background(), s, "a/b", pull, s.Review,
		config.Review{Approve: true, OnlyPeopleApprove: s.Only, NotApproved: config.NotApproved})
}

func TestDecidesAsRecorded(t *testing.T) {
	var cases []*situation
	load(t, "decisions.json", &cases)
	if len(cases) < 300 {
		t.Fatal(len(cases))
	}
	for _, one := range cases {
		got, err := one.decide()
		if err != nil || got != one.Decision || !slices.Equal(one.got, one.Asked) {
			t.Errorf("%+v %v after %v\ninstead of\n%+v after %v", got, err, one.got, one.Decision, one.Asked)
		}
	}
}

func TestNoApprovalWithoutAnAnswer(t *testing.T) {
	for _, broken := range []string{"conversations", "merge_base", "changed_files", "ci"} {
		one := &situation{Review: &Review{Base: "b1", State: "done", Verdict: "ok"}, Base: "b1", Checks: map[string]string{"T": "passed"}, broken: broken}
		if got, err := one.decide(); err == nil || got.State == Yes {
			t.Error(broken, got, err)
		}
	}
	one := &situation{Review: &Review{Base: "b1", State: "done", Verdict: "ok"}, Base: "b1", Checks: map[string]string{"T": "passed", "X": "new state"}}
	if got, err := one.decide(); err != nil || got.State != No {
		t.Error("an unknown state of a check counts as green:", got, err)
	}
	if got, err := Decide(context.Background(), one, "a/b", platform.Pull{}, one.Review, config.Review{}); err != nil || got.State != No {
		t.Error("approves where nobody has switched it on:", got, err)
	}
}

func TestPatternsAsRecorded(t *testing.T) {
	var lines []json.RawMessage // first the paths, then the patterns with the numbers of the paths that they cover
	load(t, "patterns.json", &lines)
	var paths []string
	if err := json.Unmarshal(lines[0], &paths); err != nil || len(lines) < 180 {
		t.Fatal(len(lines), err)
	}
	for _, line := range lines[1:] {
		var one struct {
			Pattern string
			Covers  []int
		}
		if err := json.Unmarshal(line, &one); err != nil {
			t.Fatal(err)
		}
		for number, path := range paths {
			if got, want := Matches(path, []string{one.Pattern}), slices.Contains(one.Covers, number); got != want {
				t.Errorf("%q covers %q: %v instead of %v", one.Pattern, path, got, want)
			}
		}
	}
}

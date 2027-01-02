package github

// @relation(REV-019, scope=file)

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
)

// recorded is a call with everything that it has to ask GitHub. The last version in Python wrote these down. They are fixed examples
// now and must not change.
type recorded struct {
	Name      string
	Arguments []json.RawMessage
	Answers   []json.RawMessage
	Denied    []string
	Requests  []request
	Count     int
	Result    any
	Error     string
	Status    int
}

type request struct {
	Method, Address, Token string
	Body                   any
}

// invented is GitHub and the broker.
type invented struct {
	t       *testing.T
	one     recorded
	got     []request
	answers []json.RawMessage
}

func (i *invented) Token(_ context.Context, name, purpose string) (string, error) {
	if name != "Mole/dig.it" {
		i.t.Error("a token for", name)
	}
	if slices.Contains(i.one.Denied, purpose) {
		status := 422
		if purpose == "advise" {
			status = 403
		}
		return "", &Error{status, "denied"}
	}
	return "for-" + purpose, nil
}

func (*invented) Name(context.Context) (string, error) { return "digger[bot]", nil }

func (*invented) Installed(context.Context) (map[string]string, error) {
	return map[string]string{"Mole/dig.it": "main"}, nil
}

func (i *invented) RoundTrip(r *http.Request) (*http.Response, error) {
	sent := request{Method: r.Method, Address: r.URL.String(), Token: strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")}
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&sent.Body); err != nil {
			i.t.Error(err)
		}
	}
	i.got = append(i.got, sent)
	if len(i.answers) == 0 {
		return nil, errors.New("nobody expects this request")
	}
	answer := i.answers[0]
	i.answers = i.answers[1:]
	status := 200
	var short struct {
		Status int
		Body   json.RawMessage
		Count  int
		Item   json.RawMessage
		Key    string
	}
	if json.Unmarshal(answer, &short) == nil {
		if short.Status != 0 && short.Body != nil {
			status, answer = short.Status, short.Body
		} else if short.Count > 0 {
			answer = json.RawMessage("[" + strings.Repeat(string(short.Item)+",", short.Count-1) + string(short.Item) + "]")
			if short.Key != "" {
				answer = json.RawMessage(fmt.Sprintf(`{%q: %s}`, short.Key, answer))
			}
		}
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(answer)), Request: r}, nil
}

func argument[T any](t *testing.T, one recorded, place int) (value T) {
	t.Helper()
	if err := json.Unmarshal(one.Arguments[place], &value); err != nil {
		t.Fatal(one.Name, place, err)
	}
	return value
}

// do calls the function with the same arguments.
func do(t *testing.T, c *Client, one recorded) (any, error) {
	ctx := context.Background()
	text := func(place int) string { return argument[string](t, one, place) }
	number := func(place int) int { return argument[int](t, one, place) }
	id := func(place int) int64 { return argument[int64](t, one, place) }
	remark := func(place int) platform.Remark { return argument[platform.Remark](t, one, place) }
	switch one.Name {
	case "access":
		return c.Access(ctx, text(0))
	case "own_name":
		return c.OwnName(ctx)
	case "installed":
		return c.Installed(ctx)
	case "open_pulls":
		return c.OpenPulls(ctx, text(0))
	case "pull":
		return c.Pull(ctx, text(0), number(1))
	case "file":
		content, exists, err := c.File(ctx, text(0), text(1))
		if !exists {
			return nil, err
		}
		return content, err
	case "newest_commit":
		return c.NewestCommit(ctx, text(0), text(1))
	case "default_commit":
		return c.DefaultCommit(ctx, text(0))
	case "merge_base":
		return c.MergeBase(ctx, text(0), text(1), text(2))
	case "group":
		return c.Group(ctx, text(0), text(1), id(2))
	case "comments":
		return c.Comments(ctx, text(0), number(1))
	case "spoken":
		return c.Spoken(ctx, text(0), text(1))
	case "reviews":
		return c.Reviews(ctx, text(0), number(1))
	case "remarks":
		return c.Remarks(ctx, text(0), number(1))
	case "conversations":
		return c.Conversations(ctx, text(0), number(1))
	case "close_conversation":
		return nil, c.CloseConversation(ctx, text(0), text(1))
	case "visible_lines":
		return c.VisibleLines(ctx, text(0), text(1), text(2))
	case "write_comment":
		return nil, c.WriteComment(ctx, text(0), number(1), text(2), id(3))
	case "rewrite_remark":
		return nil, c.RewriteRemark(ctx, text(0), id(1), text(2))
	case "rewrite_review":
		return nil, c.RewriteReview(ctx, text(0), number(1), id(2), text(3))
	case "write_file_remark":
		return nil, c.WriteFileRemark(ctx, text(0), number(1), text(2), remark(3))
	case "write_review":
		return nil, c.WriteReview(ctx, text(0), number(1), text(2), text(3), argument[[]platform.Remark](t, one, 4))
	case "approvals":
		return c.Approvals(ctx, text(0), number(1))
	case "approve":
		return nil, c.Approve(ctx, text(0), number(1), text(2), text(3))
	case "dismiss":
		return nil, c.Dismiss(ctx, text(0), number(1), id(2), text(3))
	case "changed_files":
		return c.ChangedFiles(ctx, text(0), number(1))
	case "ci":
		return c.CI(ctx, text(0), text(1))
	case "mark_seen":
		return nil, c.MarkSeen(ctx, text(0), id(1))
	case "show_check":
		return c.ShowCheck(ctx, text(0), text(1), id(2), id(3), text(4), argument[platform.Check](t, one, 5))
	case "write_issue":
		return c.WriteIssue(ctx, text(0), text(1), text(2), text(3), number(4))
	case "write_advisory":
		return c.WriteAdvisory(ctx, text(0), text(1), text(2), text(3), text(4))
	case "propose_file":
		return c.ProposeFile(ctx, text(0), text(1), text(2), text(3), text(4), text(5))
	}
	t.Fatal("Go does not have", one.Name)
	return nil, nil
}

func calls(t *testing.T) (found []recorded) {
	t.Helper()
	data, err := os.ReadFile("testdata/calls.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &found); err != nil || len(found) < 80 {
		t.Fatal(len(found), err)
	}
	return found
}

// @relation(REV-043, REV-113, REV-118, scope=function)
func TestDoesWhatWasRecorded(t *testing.T) {
	for number, one := range calls(t) {
		t.Run(fmt.Sprintf("%d-%s", number, one.Name), func(t *testing.T) {
			hub := &invented{t: t, one: one, answers: one.Answers}
			c := NewClient("https://git.example.com", 42, hub)
			c.http.Transport = hub
			result, err := do(t, c, one)

			if len(hub.got) != one.Count {
				t.Errorf("%d requests instead of %d", len(hub.got), one.Count)
			}
			got := hub.got
			if len(got) >= 10 {
				got = []request{got[0], got[1], got[len(got)-1]}
			}
			for i := range min(len(got), len(one.Requests)) {
				if !reflect.DeepEqual(got[i], one.Requests[i]) {
					t.Errorf("request %d:\n  %v\ninstead of\n  %v", i, got[i], one.Requests[i])
				}
			}
			if one.Error != "" {
				if err == nil || StatusOf(err) != one.Status {
					t.Fatalf("%v instead of %d %s", err, one.Status, one.Error)
				}
				if words := strings.Split(one.Error, ":"); one.Error != "unusable" && !strings.HasPrefix(err.Error(), words[0]) && !strings.Contains(one.Error, "no usable answer") {
					t.Errorf("%s\ninstead of\n%s", err, one.Error)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			text, _ := json.Marshal(result)
			var same any
			if err := json.Unmarshal(text, &same); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(same, one.Result) {
				t.Errorf("%v\ninstead of\n%v", same, one.Result)
			}
		})
	}
}

// @relation(REV-035, scope=function)
func TestAddressesOfBothKindsOfServers(t *testing.T) {
	for server, want := range map[string][2]string{config.GitHub: {"https://api.github.com/repos/Mole/dig.it", "https://api.github.com/graphql"},
		"https://git.example.com:8443": {"https://git.example.com:8443/api/v3/repos/Mole/dig.it", "https://git.example.com:8443/api/graphql"}} {
		hub := &invented{t: t, answers: []json.RawMessage{json.RawMessage(`{"id": 5, "full_name": "a/b"}`), json.RawMessage(`{"data": {}}`)}}
		c := NewClient(server, 42, hub)
		c.http.Transport = hub
		_, err := c.Number(t.Context(), "Mole/dig.it")
		if err = errors.Join(err, c.CloseConversation(t.Context(), "Mole/dig.it", "T1")); err != nil || len(hub.got) != 2 || hub.got[0].Address != want[0] || hub.got[1].Address != want[1] {
			t.Errorf("%s: %v %v", server, hub.got, err)
		}
		if access, err := c.Access(t.Context(), "Mole/dig.it"); err != nil || access.Address != server+"/Mole/dig.it.git" {
			t.Error(access.Address, err)
		}
	}
}

// The right to write code is only used for two things, whatever else was recorded.
//
// @relation(REV-041, scope=function)
func TestOnlyTwoCallsWriteCode(t *testing.T) {
	users := map[string]bool{}
	for _, one := range calls(t) {
		for _, sent := range one.Requests {
			if sent.Token == "for-close" {
				users[one.Name] = true
			}
		}
		if slices.Contains(one.Denied, "close") {
			users[one.Name] = true
		}
	}
	if want := map[string]bool{"close_conversation": true, "propose_file": true}; !reflect.DeepEqual(users, want) {
		t.Errorf("%v", users)
	}
}

func TestTokensStayOutOfTexts(t *testing.T) {
	access := platform.Access{Address: "https://x/a/b.git", User: "u", Token: "ghs_secret"}
	if text := fmt.Sprintf("%v %s", access, access); strings.Contains(text, "ghs_") {
		t.Error(text)
	}
	c := NewClient("https://git.example.com", 42, &invented{t: t})
	if err := c.Approve(context.Background(), "Mole/dig.it", 3, "", "x"); err == nil {
		t.Error("approves whatever comes next")
	}
}

// As many comments as a page has, each as long as GitHub allows, with characters that need the most space.
func TestStrangersCannotMakeAPageTooLong(t *testing.T) {
	item := `{"id": 1, "body": "` + strings.Repeat(`\u003c`, 65_536) + `", "created_at": "c", "updated_at": "u", "path": "a"}`
	page := json.RawMessage(fmt.Sprintf(`{"count": 100, "item": %s, "key": ""}`, item))
	hub := &invented{t: t, answers: []json.RawMessage{page, json.RawMessage("[]")}}
	c := NewClient("https://git.example.com", 42, hub)
	c.http.Transport = hub
	found, err := c.Comments(context.Background(), "Mole/dig.it", 3)
	if err != nil || len(found) != 100 || len(found[99].Text) != 65_536 {
		t.Error(len(found), err)
	}
}

func TestErrorsOfGraphQLAreNamed(t *testing.T) {
	hub := &invented{t: t, answers: []json.RawMessage{json.RawMessage(`{"data": null, "errors": [{"type": "RATE_LIMITED", "message": "slow down"}]}`)}}
	c := NewClient("https://git.example.com", 42, hub)
	c.http.Transport = hub
	if _, err := c.Conversations(context.Background(), "Mole/dig.it", 3); err == nil || !strings.Contains(err.Error(), "RATE_LIMITED slow down") {
		t.Error(err)
	}
}

func TestNumberOfARepository(t *testing.T) {
	hub := &invented{t: t, answers: []json.RawMessage{json.RawMessage(`{"id": 5, "full_name": "a/b"}`), json.RawMessage(`{}`)}}
	c := NewClient("https://git.example.com", 42, hub)
	c.http.Transport = hub
	if number, err := c.Number(context.Background(), "Mole/dig.it"); number != 5 || err != nil {
		t.Error(number, err)
	}
	if number, err := c.Number(context.Background(), "Mole/dig.it"); err == nil {
		t.Error(number)
	}
	if hub.got[0].Address != "https://git.example.com/api/v3/repos/Mole/dig.it" || hub.got[0].Token != "for-read" {
		t.Error(hub.got[0])
	}
}

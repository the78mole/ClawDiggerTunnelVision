package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"
)

type host struct {
	seen  []string
	plan  error
	reply error
}

func (h *host) note(text string, more ...any) { h.seen = append(h.seen, fmt.Sprintf(text, more...)) }

func (h *host) Plan(_ context.Context, plan Plan) (map[string]string, error) {
	h.note("plan %+v", plan)
	return map[string]string{"new": "neu"}, h.plan
}

func (h *host) Guide(_ context.Context, request *Request) (*Answer, error) {
	h.note("guide %d", request.Most)
	return &Answer{Message: json.RawMessage(`{"g":1}`)}, h.reply
}

func (h *host) Message(context.Context, *Request) (*Answer, error) {
	h.note("message")
	return &Answer{Message: json.RawMessage(`{"a":1}`)}, h.reply
}

func (h *host) Check(_ context.Context, check Check) (json.RawMessage, error) {
	h.note("check {%d %s}", check.Number, check.Files)
	return json.RawMessage(`{"rows":[]}`), h.reply
}

func (h *host) List(_ context.Context, name string) (string, error) {
	h.note("list %s", name)
	return "2027-01-01", h.reply
}

func (h *host) Progress(_ context.Context, progress Progress) error {
	h.note("progress %d", progress.Done)
	return nil
}

// play is an engine that sends its lines and gives the answers.
func play(t *testing.T, with *host, lines ...string) (*Result, error, []string) {
	t.Helper()
	here, there := net.Pipe()
	answers := make(chan []string, 1)
	go func() {
		defer there.Close()
		source := bufio.NewReader(there)
		first, _ := source.ReadString('\n')
		pack := make([]byte, 4)
		_, _ = io.ReadFull(source, pack)
		found := []string{first + string(pack)}
		for _, line := range lines {
			if _, err := io.WriteString(there, line+"\n"); err != nil {
				break
			}
			if strings.HasPrefix(line, `{"ask"`) {
				answer, err := source.ReadString('\n')
				if err != nil {
					break
				}
				found = append(found, strings.TrimSpace(answer))
			}
		}
		answers <- found
	}()
	result, err := Run(t.Context(), here, Job{Base: "b", Head: "h", Settings: json.RawMessage("{}"), Earlier: json.RawMessage("[]"), Pack: 4, Guide: "claude-haiku-5-5", OnlyGuide: onlyGuide, Whole: step},
		strings.NewReader("PACKmore"), Policy{Model: "claude-opus-5-6", Effort: "high", Hour: false}, with)
	return result, err, <-answers
}

const planned = `{"ask":"plan","unread":["a"],"same":false,"free":false,"skip":"","lines":7}`

func TestSession(t *testing.T) {
	message := `{"ask":"message","request":` + string(requests(t)[0].Request) + `}`
	check := `{"ask":"check","job":{"number":3,"files":{"\udcff.py":"eA==","\udcfe.py":""}}}`
	list := `{"ask":"list","name":"rustsec"}`
	with := &host{}
	result, err, answers := play(t, with, planned, `{"tell":"progress","progress":{"steps":["a"],"done":1,"found":[],"dropped":[],"decided":false}}`, message, check, list,
		`{"result":{"review":{"findings":[{},{"a":1}]},"text":"T","lines":7,"findings":2}}`)
	if err != nil || result.Text != "T" || result.Lines != 7 || result.Findings != 2 || string(result.Review) != `{"findings":[{},{"a":1}]}` {
		t.Fatal(result, err)
	}
	if want := []string{"plan {Unread:[a] Same:false Free:false Skip: Lines:7}", "progress 1", "message", `check {3 {"\udcff.py":"eA==","\udcfe.py":""}}`, "list rustsec"}; !reflect.DeepEqual(with.seen, want) {
		t.Errorf("%q", with.seen)
	}
	if !strings.HasSuffix(answers[0], `"pack":4,"whole":""}`+"\nPACK") || !reflect.DeepEqual(answers[1:], []string{`{"answer":{"texts":{"new":"neu"}}}`,
		`{"answer":{"message":{"a":1},"batched":false}}`, `{"answer":{"rows":[]}}`, `{"answer":"2027-01-01"}`}) {
		t.Errorf("%q", answers)
	}
	// The engine learns that it does not get something, and goes on.
	result, err, answers = play(t, &host{reply: Refused("no")}, planned, message, check, list, `{"result":{"skip":"nothing"}}`)
	if err != nil || result.Skip != "nothing" || !reflect.DeepEqual(answers[2:], []string{`{"error":"no"}`, `{"error":"no"}`, `{"error":"no"}`}) {
		t.Error(result, err, answers)
	}
	pause := &Pause{Reason: "limit"}
	if _, err, answers := play(t, &host{reply: pause}, planned, message); !errors.Is(err, pause) || len(answers) != 2 {
		t.Error("a pause does not end the connection", err, answers)
	}
	if _, err, _ := play(t, &host{plan: pause}, planned, message); !errors.Is(err, pause) {
		t.Error(err)
	}
	var failed Failed
	if _, err, _ := play(t, &host{}, planned, `{"failed":"ProviderError: x"}`); !errors.As(err, &failed) || failed != "ProviderError: x" {
		t.Error(err)
	}
}

func TestHostileEngine(t *testing.T) {
	message := `{"ask":"message","request":` + string(requests(t)[0].Request) + `}`
	many := []string{planned}
	for range maxRequests + 1 {
		many = append(many, message)
	}
	for name, lines := range map[string][]string{
		"nothing": {}, "no JSON": {"x"}, "unknown": {"{}"}, "unknown question": {planned, `{"ask":"key"}`}, "before the plan": {message},
		"two plans": {planned, planned}, "no plan": {`{"result":{"skip":"x"}}`}, "no review": {planned, `{"result":{"text":"x"}}`},
		"no finding": {planned, `{"result":{"review":{"findings":[null]},"findings":1}}`}, "other findings": {planned, `{"result":{"review":{"findings":[{}]},"findings":2}}`},
		"findings of another kind": {planned, `{"result":{"review":{"findings":{}},"findings":0}}`},
		"negative":                 {planned, `{"result":{"review":{},"findings":-1}}`}, "goes on": {planned, `{"result":{"skip":"x"}}`, message},
		"negative plan": {`{"ask":"plan","lines":-1}`}, "no analyser": {planned, `{"ask":"check"}`}, "no files": {planned, `{"ask":"check","job":{"number":1}}`}, "files in a list": {planned, `{"ask":"check","job":{"number":1,"files":[]}}`}, "bad analyser": {planned, `{"ask":"check","job":{"number":-1}}`},
		"bad request": {planned, `{"ask":"message","request":{"tools":[{"type":"web_fetch_20260318"}]}}`}, "only a result": {planned, `{"result":null}`}, "many": many,
	} {
		with := &host{}
		if result, err, _ := play(t, with, lines...); result != nil || !errors.Is(err, ErrBroken) {
			t.Errorf("%s: %v %v", name, result, err)
		}
		if name == "before the plan" && len(with.seen) != 0 {
			t.Error("costs before the limits are checked")
		}
	}
}

func TestEndsWithTheContext(t *testing.T) {
	here, there := net.Pipe()
	defer there.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := Run(ctx, here, Job{}, strings.NewReader(""), Policy{}, &host{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
}

func TestGuideHasRulesOfItsOwn(t *testing.T) {
	good := `{"ask":"message","guide":true,"request":` + strings.Replace(string(requests(t)[0].Request), "claude-opus-5-6", "claude-haiku-5-5", 1) + `}`
	good = strings.Replace(good, `"effort":"high"`, `"effort":"medium"`, 1)
	withTools := strings.Replace(string(requests(t)[4].Request), "claude-opus-5-6", "claude-haiku-5-5", 1)
	withTools = `{"ask":"message","guide":true,"request":` + strings.Replace(withTools, `"effort":"high"`, `"effort":"medium"`, 1) + `}`
	const end = `{"result":{"review":{"findings":[]},"guide":{"summary":"x","parts":[]}}}`
	with := &host{}
	result, err, _ := play(t, with, planned, good, end)
	if err != nil || string(result.Guide) != `{"summary":"x","parts":[]}` || len(with.seen) != 2 || !strings.HasPrefix(with.seen[1], "guide ") {
		t.Error(result, err, with.seen)
	}
	for name, lines := range map[string][]string{
		"before the plan": {good}, "the large model": {planned, strings.Replace(good, "claude-haiku-5-5", "claude-opus-5-6", 1)}, "tools": {planned, withTools},
		"an unreadable guide": {planned, strings.Replace(end, `"summary"`, `"text"`, 1)}, "an unreadable price": {planned, strings.Replace(end, `"parts"`, `"dollars":"5","parts"`, 1)}, "another kind": {planned, strings.Replace(end, `{"summary":"x","parts":[]}`, `[]`, 1)},
	} {
		if result, err, _ := play(t, &host{}, lines...); result != nil || !errors.Is(err, ErrBroken) {
			t.Errorf("%s: %v %v", name, result, err)
		}
	}
	// Only a guide: nothing else is possible.
	onlyGuide = true
	defer func() { onlyGuide = false }()
	if result, err, _ := play(t, &host{}, good, `{"result":{"guide":null}}`); err != nil || string(result.Guide) != "null" {
		t.Error(result, err)
	}
	for name, lines := range map[string][]string{
		"a plan": {planned}, "the review": {strings.Replace(good, `"guide":true,`, "", 1)}, "a list": {`{"ask":"list","name":"rustsec"}`}, "no guide": {good, `{"result":{"skip":"x"}}`},
	} {
		if result, err, _ := play(t, &host{}, lines...); result != nil || !errors.Is(err, ErrBroken) {
			t.Errorf("only a guide, %s: %v %v", name, result, err)
		}
	}
}

// onlyGuide is for the jobs of play.
var onlyGuide bool

// step is for the jobs of play.
var step Step

func TestStepsOfAWholeRepository(t *testing.T) {
	message := `{"ask":"message","request":` + string(requests(t)[0].Request) + `}`
	const review = `{"result":{"review":{"findings":[]}}}`
	defer func() { step = "" }()
	for _, one := range []struct {
		name  string
		step  Step
		lines []string
		good  bool
	}{
		{"split", Split, []string{`{"result":{"parts":[{"lines":5,"files":["a"]}],"left_out":["b"]}}`}, true},
		{"nothing to split", Split, []string{`{"result":{"parts":[],"left_out":[]}}`}, true},
		{"split asks the model", Split, []string{planned, message}, false}, {"split has a plan", Split, []string{planned}, false},
		{"a part without files", Split, []string{`{"result":{"parts":[{"lines":5,"files":[]}]}}`}, false},
		{"a file without a name", Split, []string{`{"result":{"parts":[{"lines":5,"files":["a",""]}]}}`}, false},
		{"fewer lines than none", Split, []string{`{"result":{"parts":[{"lines":-5,"files":["a"]}]}}`}, false},
		{"part", Review, []string{planned, message, review}, true}, {"part without a plan", Review, []string{message, review}, false},
		{"part with a guide", Review, []string{planned, strings.Replace(message, `"ask"`, `"guide":true,"ask"`, 1), review}, false},
		{"part that is skipped", Review, []string{planned, `{"result":{"skip":"x"}}`}, false},
		{"combine", Combine, []string{planned, review}, true}, {"combine asks the model", Combine, []string{planned, message, review}, false},
	} {
		step = one.step
		result, err, _ := play(t, &host{}, one.lines...)
		if (err == nil) != one.good || err != nil && !errors.Is(err, ErrBroken) || (result != nil) != one.good {
			t.Errorf("%s: %+v %v", one.name, result, err)
		}
		if one.name == "split" && (len(result.Parts) != 1 || result.Parts[0].Lines != 5 || len(result.LeftOut) != 1) {
			t.Errorf("%+v", result)
		}
	}
}

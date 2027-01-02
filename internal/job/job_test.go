package job

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/analysers"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/engine"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/recipe"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

// TestMain is also the program for our own small analysers, as clawdigger-engine is.
func TestMain(m *testing.M) {
	if code, known := analysers.Tool(os.Args[1:], os.Stdout, os.Stderr); known {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

// host is the coordinator behind the real checks of every message.
type host struct {
	engine.Checkers
	answers []string // of the model
	guides  []string
	plans   []engine.Plan
	asked   []string
	steps   int
}

func (h *host) Plan(_ context.Context, plan engine.Plan) (map[string]string, error) {
	h.plans = append(h.plans, plan)
	return nil, nil
}

func (h *host) answer(from *[]string, request *engine.Request) (*engine.Answer, error) {
	h.asked = append(h.asked, string(request.Body))
	if len(*from) == 0 {
		return nil, engine.Refused("a limit")
	}
	next := (*from)[0]
	*from = (*from)[1:]
	if next == "" {
		return nil, &engine.Pause{Reason: "limit"}
	}
	if !strings.HasPrefix(next, "[") || strings.HasPrefix(next, "[1") {
		text, _ := json.Marshal(next)
		return &engine.Answer{Message: json.RawMessage(`{"stop_reason":"end_turn","content":[{"type":"text","text":` + string(text) + `}],"usage":{}}`)}, nil
	}
	return &engine.Answer{Message: json.RawMessage(`{"stop_reason":"tool_use","content":` + next + `,"usage":{}}`)}, nil
}

func (h *host) Message(_ context.Context, request *engine.Request) (*engine.Answer, error) {
	return h.answer(&h.answers, request)
}

func (h *host) Guide(_ context.Context, request *engine.Request) (*engine.Answer, error) {
	return h.answer(&h.guides, request)
}

func (h *host) List(context.Context, string) (string, error) {
	return "", engine.Refused("no list: down")
}

func (h *host) Progress(context.Context, engine.Progress) error { h.steps++; return nil }

func text(data string) *string { return &data }

// repository has the target branch and a pull request with two names that are no text, and would be one as U+FFFD.
func repository(t *testing.T) (folder string, names []string) {
	t.Helper()
	return recipe.Build(t, []recipe.Commit{
		{Files: []recipe.File{{Path: "a.json", Data: text("1\n")}}},
		{Files: []recipe.File{{Path: "a.json", Data: text("{\n")}, {Path: "\u00ff.json", Data: text("[\n")}, {Path: "\u00fe.json", Data: text("\n[\n")}}, Parents: []int{0}}})
}

// checkers stands for the container with the analysers, and does what clawdigger-checkers does there.
func checkers(t *testing.T) engine.Checkers {
	t.Helper()
	path := filepath.Join(t.TempDir(), "c")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			job, _ := io.ReadAll(connection)
			_, _ = connection.Write(analysers.Answer(context.Background(), job, ""))
			_ = connection.Close()
		}
	}()
	return engine.Checkers(path)
}

// play a job through both sides of the connection, with the analysers that are part of the program.
func play(t *testing.T, folder string, names []string, job engine.Job, damage func([]byte) []byte, h *host) (*engine.Result, error) {
	t.Helper()
	pack := func(arguments ...string) []byte {
		command := exec.Command("git", append([]string{"-C", folder}, arguments...)...)
		command.Stdin = strings.NewReader(strings.Join(names, "\n"))
		data, err := command.Output()
		if err != nil {
			t.Fatal(err)
		}
		return data
	}("pack-objects", "--revs", "-q", "--stdout")
	settings, err := config.Parse("github: {app_id: 1, private_key_file: /k}\nrepositories: [a/b]\n")
	if err != nil {
		t.Fatal(err)
	}
	settings.Review.CleanCode = false
	if job.Settings, err = json.Marshal(settings.Review); err != nil {
		t.Fatal(err)
	}
	job.Head, job.Marker, job.Pack, job.Earlier = names[1], "m", int64(len(pack)), json.RawMessage("[]")
	if job.Whole == "" {
		job.Base = names[0]
	}
	if damage != nil {
		pack = damage(pack)
	}
	h.Checkers = checkers(t)
	path := filepath.Join(t.TempDir(), "s")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ended := make(chan error, 1)
	go func() {
		connection, err := listener.Accept()
		if err != nil {
			ended <- err
			return
		}
		defer connection.Close()
		ended <- Do(t.Context(), connection, connection)
	}()
	connection, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	policy := engine.Policy{Model: settings.Review.Model, Effort: settings.Review.Effort, Hour: job.CacheHour}
	result, err := engine.Run(t.Context(), connection, job, bytes.NewReader(pack), policy, h)
	if problem := <-ended; err == nil && problem != nil {
		t.Error(problem)
	}
	return result, err
}

const (
	nothing = `{"findings":[],"decisions":[],"earlier":[]}`
	guided  = `{"summary":"It adds.","parts":[{"title":"New","text":"Look.","files":["a.json","gone"]}]}`
)

// @relation(REV-903, REV-108, scope=function)
func TestWholeWay(t *testing.T) {
	folder, names := repository(t)
	h := &host{answers: []string{`[{"type":"thinking","thinking":"","signature":"eA=="},{"type":"tool_use","id":"t1","name":"read_file","input":{"path":"a.json","first_line":1,"last_line":null}}]`,
		strings.Replace(nothing, `"findings":[]`, `"findings":[{"kind":"defect","rule":"","severity":"high","path":"a.json","line":1,"title":"ä","text":"x","analyser":"syntax","security":true}]`, 1), nothing,
		strings.Replace(nothing, `"decisions":[]`, `"decisions":[{"number":1,"decision":"keep","reason":""}]`, 1)}, guides: []string{guided}}
	result, err := play(t, folder, names, engine.Job{Guide: "claude-haiku-5-5", LookAgain: true, CacheHour: true}, nil, h)
	if err != nil || result.Findings != 1 || result.Lines != 4 || !strings.Contains(result.Text, "### [high] ä") || !strings.Contains(string(result.Guide), `"files":["a.json"]`) || h.steps != 5 || len(h.asked) != 5 {
		t.Fatalf("%+v %v %d %d", result, err, h.steps, len(h.asked))
	}
	// The real analyser has seen each of the files, also those whose names are the same as soon as somebody reads them as text.
	for _, hint := range []string{`a.json:2 syntax syntax: `, `\\xff.json:2 syntax syntax: Expecting value`, `\\xfe.json:3 syntax syntax: Expecting value`} {
		if !strings.Contains(h.asked[0], hint) {
			_, material, _ := strings.Cut(h.asked[0], "--- m messages")
			t.Errorf("%s is missing in\n%.900s", hint, material)
		}
	}
	if !strings.Contains(h.asked[1], `a.json, lines 1 to 1 of 1\n1\t{`) {
		t.Error("the tool has not read the file")
	}
}

// @relation(REV-006, scope=function)
func TestReviewSurvivesABrokenGuide(t *testing.T) {
	folder, names := repository(t)
	for _, guide := range []string{"[1]", "{", "null", `{"summary":"x"}`, `{"summary":null,"parts":[]}`, `{"summary":"x","parts":[{}]}`, `{"summary":"x","parts":[{"title":"","text":"","files":7}]}`, "refused"} {
		h := &host{answers: []string{nothing, nothing}, guides: []string{guide}}
		if guide == "refused" {
			h.guides = nil
		}
		if result, err := play(t, folder, names, engine.Job{Guide: "claude-haiku-5-5", LookAgain: true}, nil, h); err != nil || string(result.Guide) != "null" || result.Text == "" {
			t.Errorf("%s: %+v %v", guide, result, err)
		}
	}
	h := &host{answers: []string{nothing, nothing}, guides: []string{""}} // a limit is no broken answer, so the review goes on later
	var pause *engine.Pause
	if _, err := play(t, folder, names, engine.Job{Guide: "claude-haiku-5-5", LookAgain: true}, nil, h); !errors.As(err, &pause) {
		t.Error(err)
	}
}

// @relation(REV-902, scope=function)
func TestWhatEndsAReview(t *testing.T) {
	folder, names := repository(t)
	var pause *engine.Pause
	if _, err := play(t, folder, names, engine.Job{}, nil, &host{answers: []string{""}}); !errors.As(err, &pause) {
		t.Error(err)
	}
	for _, one := range []struct {
		names  []string
		job    engine.Job
		damage func([]byte) []byte
		want   string
	}{
		{names, engine.Job{}, nil, "ProviderError: a limit"},
		{names, engine.Job{}, func(pack []byte) []byte { return append(pack[:len(pack)-30:len(pack)-30], make([]byte, 30)...) }, "SnapshotError: git index-pack: "},
		{names, engine.Job{Whole: engine.Review, Files: []string{"gone"}}, nil, "SnapshotError: the part has no files"},
		{names, engine.Job{Since: strings.Repeat("f", 40)}, nil, "SnapshotError: fatal: Needed a single revision"},
	} {
		var failed engine.Failed
		if _, err := play(t, folder, one.names, one.job, one.damage, &host{}); !errors.As(err, &failed) || !strings.HasPrefix(string(failed), one.want) || strings.Contains(string(failed), os.TempDir()) {
			t.Errorf("%v instead of %s", err, one.want)
		}
	}
}

// An engine without a complete job ends, and says nothing.
func TestBrokenOrders(t *testing.T) {
	for _, given := range []string{"", "{", "{}", "x\n", "[]\n", `{"pack":9}` + "\n12", `{"pack":-1}` + "\n"} {
		var out bytes.Buffer
		if err := Do(t.Context(), strings.NewReader(given), &out); err == nil || out.Len() > 0 {
			t.Error(given, err, out.String())
		}
	}
}

// Nobody may approve by itself what the model has not seen, also after the next push.
//
// @relation(REV-129, scope=function)
func TestDeletedFilesOfAVeryLargeChangeAreNotRead(t *testing.T) {
	folder, names := recipe.Build(t, []recipe.Commit{
		{Files: []recipe.File{{Path: "large.py", Data: text("a line that is gone\n"), Times: 100_000}, {Path: "a.py", Data: text("a\n")}}},
		{Files: []recipe.File{{Path: "large.py"}, {Path: "a.py", Data: text("b\n")}}, Parents: []int{0}},
		{Files: []recipe.File{{Path: "a.py", Data: text("c\n")}}, Parents: []int{1}},
	})
	settings := config.Defaults()
	for _, one := range []struct {
		since  string
		before []string
		head   int
	}{{"", nil, 1}, {names[1], []string{"large.py"}, 2}} {
		s, err := snapshot.Open(t.Context(), folder, names[0], names[one.head], snapshot.Options{Since: one.since})
		if err != nil {
			t.Fatal(err)
		}
		if p, err := planned(s, &settings, nil, true, one.before); err != nil || !reflect.DeepEqual(p.Unread, []string{"large.py"}) {
			t.Errorf("%+v %v", p, err)
		}
	}
	h := &host{answers: []string{nothing, nothing, nothing}}
	result, err := play(t, folder, names[:2], engine.Job{LookAgain: true}, nil, h)
	if err != nil || !strings.Contains(result.Text, "| deleted files | 1 | content not read, because the change is very large | 0 |") ||
		!strings.Contains(h.asked[0], `because the change is very large\nlarge.py\n`) || strings.Contains(h.asked[0], "a line that is gone") {
		t.Errorf("%+v %v", result, err)
	}
}

// @relation(REV-015, scope=function)
func TestPureUpdatesAreSkipped(t *testing.T) {
	folder, names := recipe.Build(t, []recipe.Commit{
		{Files: []recipe.File{{Path: "a.py", Data: text("a\n")}}},
		{Files: []recipe.File{{Path: "uv.lock", Data: text("x\n")}, {Path: "data/a.csv", Data: text("1\n")}}, Parents: []int{0}},
		{Files: []recipe.File{{Path: "b.py", Data: text("b\n")}}, Parents: []int{1}},
	})
	settings := config.Defaults()
	for head, skip := range map[int]string{1: onlyIgnored, 2: ""} {
		s, err := snapshot.Open(t.Context(), folder, names[0], names[head], snapshot.Options{Ignore: settings.Ignore})
		if err != nil {
			t.Fatal(err)
		}
		if p, err := planned(s, &settings, nil, true, nil); err != nil || p.Skip != skip {
			t.Errorf("%d: %+v %v", head, p, err)
		}
	}
}

package review

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/recipe"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

// What a whole review asks and makes of the answers is compared with recorded cases in the package job. Here is what these do not
// survive, or does in another way.

// reply of the model.
func reply(stop string, blocks ...any) string {
	data, _ := json.Marshal(map[string]any{"stop_reason": stop, "content": blocks, "usage": map[string]any{"input_tokens": 100_000, "output_tokens": 1000}})
	return string(data)
}

func inText(text string) string { return reply("end_turn", object{"type": "text", "text": text}) }

// scripted is a model with these answers. It keeps the requests.
func scripted(asked *[]string, answers ...string) *Model {
	return &Model{Name: "claude-sonnet-5-6", Effort: "low", Send: func(_ context.Context, request json.RawMessage) (*Answer, error) {
		if asked != nil {
			*asked = append(*asked, string(request))
		}
		if len(answers) == 0 {
			return nil, &ModelError{"no more answers"}
		}
		next := answers[0]
		answers = answers[1:]
		return &Answer{Message: json.RawMessage(next)}, nil
	}}
}

// @relation(REV-025, scope=function)
func TestAnswersThatDoNotFit(t *testing.T) {
	good := `{"kind":"defect","rule":"","severity":"low","path":"a","line":1,"title":"","text":""}`
	for given, want := range map[string]string{
		`{"findings":[` + good + `]}`: "", `{"findings":[],"decisions":null,"more":1}`: "", "{}": "", `{"findings":[` + strings.Replace(good, `"line":1`, `"line":1.0`, 1) + `]}`: "",
		`{"findings":[` + strings.Replace(good, `"line":1`, `"line":1e999`, 1) + `]}`: "",
		`{"findings":[` + strings.Replace(good, `"line":1`, `"line":1.5`, 1) + `]}`:   "a number is not whole",
		`{"findings":[` + strings.Replace(good, `"line":1`, `"line":"1"`, 1) + `]}`:   "a whole number is missing",
		`{"findings":[` + strings.Replace(good, `"line":1`, `"line":null`, 1) + `]}`:  "it does not fit the schema",
		`{"findings":[` + strings.Replace(good, `"rule":"",`, "", 1) + `]}`:           "it does not fit the schema",
		`{"findings":[` + strings.Replace(good, `"defect"`, `"other"`, 1) + `]}`:      "it does not fit the schema",
		`{"findings":[null]}`: "it does not fit the schema", `{"findings":{}}`: `object in "Findings"`, "null": "it does not fit the schema", "[1]": `array in ""`, "3": `number in ""`, "": "unexpected end of JSON input (byte 0)",
		`{"findings":[]} x`: "invalid character 'x' after top-level value (byte 17)", strings.Repeat("[", 20_000): "exceeded max depth (byte 10001)",
		`{"decisions":[{"number":1,"decision":"keep"}]}`: "", `{"decisions":[{"number":1,"decision":"correct","reason":""}]}`: "it does not fit the schema",
		`{"decisions":[{"number":1,"decision":"drop"}]}`: "it does not fit the schema", `{"earlier":[{"number":1,"state":"fixed"}]}`: "it does not fit the schema",
	} {
		found := &answer{}
		used, err := scripted(nil, inText(given)).ask(t.Context(), "S", "M", "T", []tool{}, answerSchema, found.read)
		got := ""
		var failed *ModelError
		if errors.As(err, &failed) {
			got = strings.TrimPrefix(failed.Text, "no readable answer: ")
		} else if err != nil {
			t.Error(err)
		}
		if !strings.Contains(strings.ToLower(got), strings.ToLower(want)) || want == "" && got != "" || used.Calls != 1 {
			t.Errorf("%.100s: %q instead of %q", given, got, want)
		}
	}
	for _, given := range []string{"", "3", `{"content":[3],"stop_reason":"end_turn"}`, `{"content":{}}`, reply("end_turn"), reply("tool_use"), reply("tool_use", object{"type": "text"}), reply(strings.Repeat("x", 9999)), "{}"} {
		var failed *ModelError
		if _, err := scripted(nil, given).ask(t.Context(), "S", "M", "T", []tool{}, answerSchema, (&answer{}).read); !errors.As(err, &failed) || len(failed.Text) > 300 {
			t.Errorf("%.100s: %v", given, err)
		}
	}
}

// @relation(REV-023, scope=function)
func TestCostLimit(t *testing.T) {
	call := reply("tool_use", object{"type": "tool_use", "id": "1", "name": "x", "input": object{}})
	for limit, want := range map[float64]string{0: "cost limit of 0.00 $ reached", 0.2: "cost limit of 0.20 $ reached", 0.3: "cost limit of 0.30 $ reached", 9: "no more answers"} {
		m := scripted(nil, call, call)
		m.MaxCost = &limit
		if _, err := m.ask(t.Context(), "S", "M", "T", []tool{}, answerSchema, (&answer{}).read); err == nil || err.Error() != want {
			t.Error(limit, err)
		}
	}
}

func text(data string) *string { return &data }

// open a small repository.
func open(t *testing.T) *snapshot.Snapshot {
	t.Helper()
	folder, names := recipe.Build(t, []recipe.Commit{
		{Files: []recipe.File{{Path: "a.py", Data: text("a = 1\n")}, {Path: "link", Data: text("/etc/passwd"), Mode: "120000"}, {Path: "long.txt", Data: text("x"), Times: maxToolText + 5}}},
		{Files: []recipe.File{{Path: "a.py", Data: text("a = 2\n")}}, Parents: []int{0}}})
	s, err := snapshot.Open(t.Context(), folder, names[0], names[1], snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// @relation(REV-017, scope=function)
func TestToolsGiveNothingAway(t *testing.T) {
	s := open(t)
	tools := toolsOf(s)
	for _, one := range []struct{ name, given, want string }{
		{"read_file", `{"path":"a.py","first_line":null,"last_line":null}`, "a.py, lines 1 to 1 of 1\n1\ta = 2"}, {"read_file", `{"path":"a.py","first_line":9e99,"last_line":-9e99}`, "a.py, lines 2147483648 to -2147483648 of 1\n"},
		{"read_file", `{"path":"link","first_line":null,"last_line":null}`, "SnapshotError: no such file: link"}, {"read_file", `{"path":"` + s.Repository + `/HEAD","first_line":null,"last_line":null}`, "SnapshotError: no such file: " + s.Repository + "/HEAD"},
		{"read_file", `{"path":7,"first_line":null,"last_line":null}`, "TypeError: path has the wrong type"}, {"read_file", `{"path":null}`, "TypeError: path has the wrong type"}, {"read_file", `{"path":"a.py","first_line":"1","last_line":null}`, "TypeError: first_line has the wrong type"},
		{"read_file", `{"path":"a.py"}`, "KeyError: 'first_line'"}, {"search", `{"pattern":"a","path":"../x"}`, "SnapshotError: fatal: :(literal)../x: '../x' is outside repository at 'the repository/.'"},
		{"search", `{"pattern":"a\u0000","path":""}`, "ValueError: embedded null byte"}, {"search", `{"pattern":"` + strings.Repeat("a", 3<<20) + `","path":""}`, "OSError: the tool did not work"}, {"search", `{"pattern":"root:","path":""}`, "no matches"},
		{"list_files", `[]`, "TypeError: the arguments are no object"}, {"list_files", "", "TypeError: the arguments are no object"}, {"list_files", "null", "TypeError: the arguments are no object"}, {"id", "{}", "KeyError: 'id'"},
	} {
		got, err := use(tools, one.name, json.RawMessage(one.given))
		if err != nil {
			got = err.Error()
		}
		if got != one.want {
			t.Errorf("%s %.80s: %.200q", one.name, one.given, got)
		}
	}
	results, err := call(t.Context(), tools, []block{{Type: "tool_use", ID: "1", Name: "read_file", Input: json.RawMessage(`{"path":"long.txt","first_line":null,"last_line":null}`)}})
	if err != nil || len(results) != 1 || results[0].Failed || !strings.HasSuffix(results[0].Content, "xxx\n[35 more characters are left out]") {
		t.Errorf("%v %.100v", err, results)
	}
}

func TestRequestThatIsTooLarge(t *testing.T) {
	var failed *ModelError
	if _, err := scripted(nil).ask(t.Context(), "S", strings.Repeat("x", maxRequest), "T", []tool{}, answerSchema, nil); !errors.As(err, &failed) || failed.Text != "the change is too large for a model" {
		t.Error(err)
	}
}

// The last version in Python has written down the results. They are fixed examples.
func TestTextsAsRecorded(t *testing.T) {
	cases := recipe.Cases[struct{ Descriptions, Endings [][2]string }](t, "testdata/texts.json")
	for _, one := range cases.Descriptions {
		if got := cleanDescription(one[0]); got != one[1] {
			t.Errorf("%q becomes %q instead of %q", one[0], got, one[1])
		}
	}
	for _, one := range cases.Endings {
		if got := ending(one[0]); got != one[1] {
			t.Errorf("%q ends with %q instead of %q", one[0], got, one[1])
		}
	}
}

// A finding survives the way to the coordinator and back, also with what only the coordinator knows.
func TestFindingsOfEarlierVersions(t *testing.T) {
	var found []Finding
	if err := json.Unmarshal([]byte(`[{"kind":"defect","rule":"r","severity":"low","path":"a","line":0,"title":"t","text":"x","origin":{"job":7,"number":2,"path":"b","line":3}},
		{"kind":"defect","search":0,"key":["a","b"],"security":true,"origin":null}]`), &found); err != nil {
		t.Fatal(err)
	}
	if one := found[0]; one.Search != 1 || one.Key == nil || one.Origin.Job != 7 || one.place() != "`a`" || found[1].Search != 0 || found[1].Origin != nil {
		t.Errorf("%+v", found)
	}
	data, err := json.Marshal(found[0])
	var back Finding
	if err != nil || !strings.Contains(string(data), `"origin":{"job":7,"number":2,"path":"b","line":3},"key":[]`) || json.Unmarshal(data, &back) != nil || !reflect.DeepEqual(back, found[0]) {
		t.Errorf("%s %v", data, err)
	}
}

func FuzzAnswers(f *testing.F) {
	for _, one := range []string{`{"findings":[{"kind":"defect","rule":"","severity":"low","path":"a","line":1,"title":"","text":""}]}`, `{"decisions":[{"number":1,"decision":"keep"}]}`,
		`{"earlier":[{"number":1,"state":"fixed","reason":"","path":"","line":1}]}`, `{"summary":"x","parts":[{"title":"","text":"","files":["a"]}]}`, `[{"kind":"defect","origin":{"job":1}}]`} {
		f.Add([]byte(one))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		found := &answer{}
		if found.read(data) == nil {
			for _, one := range found.findings {
				if one.Kind != defect && one.Severity != none {
					t.Error("a remark with a severity")
				}
			}
			if back := numbered(found.findings); !json.Valid([]byte(back)) {
				t.Error(back)
			}
		}
		_ = readGuide(data, &Described{})
		var stored []Finding
		_ = json.Unmarshal(data, &stored)
		result := newResult("m", "b", "h")
		result.addRequirements(nil, stored)
		_ = result.Markdown()
	})
}

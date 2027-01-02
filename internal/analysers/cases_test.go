package analysers

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/recipe"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/report"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

// The last version in Python wrote down the cases in testdata. They are fixed examples now and must not change. Texts that
// can contain anything have one character for every byte there, see recipe.

func latin(text string) string {
	var out strings.Builder
	for _, one := range []byte(text) {
		out.WriteRune(rune(one))
	}
	return out.String()
}

func latins(texts []string) []string {
	out := []string{}
	for _, text := range texts {
		out = append(out, latin(text))
	}
	return out
}

// kept is the form in which the cases have long texts.
func kept(text string) string {
	if size := utf8.RuneCountInString(text); size > 300 {
		return fmt.Sprintf("%d %x", size, sha256.Sum256([]byte(text)))
	}
	return text
}

// same compares what is the same as JSON.
func same(t *testing.T, name string, got any, want json.RawMessage) {
	t.Helper()
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	_, _ = json.Unmarshal(raw, &a), json.Unmarshal(want, &b)
	if !reflect.DeepEqual(a, b) {
		t.Errorf("%s: %.700s\ninstead of\n%.700s", name, raw, want)
	}
}

func TestOutputsAsRecorded(t *testing.T) {
	type output struct {
		Number       int
		Out, Problem string
		Code         int
	}
	real := recipe.Cases[[]output](t, "testdata/outputs.json")
	plain := map[int]json.RawMessage{}
	for i, one := range recipe.Cases[[]struct {
		output
		Base   *int
		Edits  [][]any
		Result json.RawMessage
	}](t, "testdata/parsed.json") {
		given := one.output
		if one.Base != nil {
			given = real[*one.Base]
			for _, edit := range one.Edits {
				out := []rune(given.Out)
				at, gone := int(edit[0].(float64)), int(edit[1].(float64))
				given.Out = string(out[:at]) + edit[2].(string) + string(out[min(len(out), at+gone):])
			}
			if len(one.Edits) == 0 {
				plain[*one.Base] = one.Result
			} else if string(one.Result) == `"same"` {
				one.Result = plain[*one.Base]
			}
		}
		folder := strings.NewReplacer("{source}", "/home/s/source")
		found := &rows{source: []string{"/home/s/source"}}
		err := All[given.Number].read(oneBreak.Replace(folder.Replace(given.Out)), oneBreak.Replace(folder.Replace(given.Problem)), given.Code, found)
		var got any
		if err != nil {
			text := err.Error()
			if !strings.HasPrefix(text, "unreadable output") && !strings.HasPrefix(text, "exit code") && !strings.HasPrefix(text, "unexpected output: KeyError") {
				text = "failed"
			}
			got = latin(text)
		} else {
			all := [][]any{}
			for _, row := range found.found {
				all = append(all, []any{latin(row.Path), row.Line, latin(row.Rule), kept(latin(row.Text))})
			}
			got = all
		}
		same(t, fmt.Sprintf("%d, %s", i, All[given.Number].Name), got, one.Result)
	}
}

func TestFilesAsRecorded(t *testing.T) {
	cases := recipe.Cases[struct {
		Applies, Analysers         [][]any
		Commands                   [][]string
		Config                     map[string]any
		Disarmed, Relative, Quoted [][2]string
		Templates                  [][]any
		Lines                      []json.RawMessage
		Sorted                     [2][]string
	}](t, "testdata/files.json")
	for _, one := range cases.Applies {
		numbers := []any{}
		for number, analyser := range All {
			if analyser.Applies(recipe.Path(one[0].(string))) {
				numbers = append(numbers, float64(number))
			}
		}
		if !reflect.DeepEqual(numbers, one[1]) {
			t.Errorf("%q: %v instead of %v", one[0], numbers, one[1])
		}
	}
	if len(All) != len(cases.Analysers) {
		t.Fatal("not the same analysers")
	}
	for i, want := range cases.Analysers {
		one := All[i]
		got := []any{one.Name, one.Pack, one.List, one.oneByOne, one.everyLine, one.needs, float64(one.found), timeout.Seconds(), float64(MaxFile)}
		if !reflect.DeepEqual(got, want) || !slices.Equal(one.command, cases.Commands[i]) {
			t.Errorf("%v %q instead of\n%v %q", got, one.command, want, cases.Commands[i])
		}
		if WithList(one.Name) != (one.List != "") {
			t.Error("the list of", one.Name)
		}
	}
	for name, want := range cases.Config {
		var got any
		if err := json.Unmarshal([]byte(settings[name]), &got); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v %v instead of %v", name, err, got, want)
		}
	}
	for _, one := range cases.Disarmed {
		if got := latin(string(disarm([]byte(recipe.Path(one[0]))))); got != one[1] {
			t.Errorf("%q: %q instead of %q", one[0], got, one[1])
		}
	}
	for _, one := range cases.Templates {
		if got := isTemplate([]byte(one[0].(string))); got != one[1] {
			t.Errorf("%q: %v", one[0], got)
		}
	}
	for _, one := range cases.Relative {
		name := strings.ReplaceAll(recipe.Path(one[0]), "{source}", "/home/s")
		if got := latin(relative(name, []string{"/home/s"})); got != one[1] {
			t.Errorf("%q: %q instead of %q", one[0], got, one[1])
		}
	}
	for _, one := range cases.Lines {
		var both []any
		_ = json.Unmarshal(one, &both)
		same(t, "lines", []any{both[0], latins(splitLines(recipe.Path(both[0].(string))))}, one)
	}
	names := []string{}
	for _, one := range cases.Sorted[0] {
		names = append(names, recipe.Path(one))
	}
	slices.SortFunc(names, ComparePaths)
	if got := latins(names); !slices.Equal(got, cases.Sorted[1]) {
		t.Errorf("%q instead of %q", got, cases.Sorted[1])
	}
	for _, one := range cases.Quoted {
		if got := quote(recipe.Path(one[0])); got != one[1] {
			t.Errorf("%s instead of %s", got, one[1])
		}
		if back, err := readJSON(one[1]); err != nil || back != recipe.Path(one[0]) {
			t.Errorf("%s becomes %q, %v", one[1], back, err)
		}
	}
}

func TestJobsAsRecorded(t *testing.T) {
	cases := recipe.Cases[struct {
		Job     string
		Answers [][2]json.RawMessage
	}](t, "testdata/jobs.json")
	files := map[string][]byte{"a b": []byte("x\x00"), "\xff\xfe": {}, "ä": []byte("\xff\xff\xff\xff\xff")}
	for _, one := range cases.Answers {
		var answer string
		_ = json.Unmarshal(one[0], &answer)
		found, err := Through(func(_ context.Context, job []byte) ([]byte, error) {
			if string(job) != cases.Job {
				t.Errorf("%s\ninstead of\n%s", job, cases.Job)
			}
			return []byte(answer), nil
		})(t.Context(), 3, files)
		var got any = "missing"
		if err == nil {
			all := [][]any{}
			for _, row := range found {
				all = append(all, []any{latin(row.Path), row.Line, row.Rule, row.Text})
			}
			got = all
		} else if !errors.Is(err, ErrNotInstalled) {
			got = kept(err.Error())
		}
		same(t, answer, got, one[1])
	}
	number, back, err := readJob(cases.Job)
	if err != nil || number != 3 || !maps.EqualFunc(back, files, bytes.Equal) {
		t.Error(number, back, err)
	}
}

func TestSyntaxAsRecorded(t *testing.T) {
	for _, one := range recipe.Cases[[][4]any](t, "testdata/syntax.json") {
		name, data := one[0].(string), []byte(recipe.Path(one[1].(string)))
		var out strings.Builder
		if err := checkSyntax("./"+name, data, &out); err != nil {
			t.Error(name, err)
		}
		var found struct {
			Line any
			Text string
		}
		_ = json.Unmarshal([]byte(out.String()), &found)
		if found.Line != one[2] || one[3] != nil && found.Text != one[3] {
			t.Errorf("%s %q: %v %s instead of %v %v", name, data, found.Line, found.Text, one[2], one[3])
		}
	}
}

// @relation(REV-070, scope=function)
func TestEmulationAsRecorded(t *testing.T) {
	cases := recipe.Cases[[][2]any](t, "testdata/emulation.json")
	sentence := cases[0][0].(string)
	for _, one := range cases[1:] {
		got := []any{}
		for _, place := range emulated([]byte(recipe.Path(one[0].(string)))) {
			got = append(got, []any{float64(place.line), place.text[:22]})
			if whole := fmt.Sprintf(emulationText, place.text); whole[strings.Index(whole, " with emulation"):] != sentence[strings.Index(sentence, " with emulation"):] {
				t.Error(whole)
			}
		}
		if !reflect.DeepEqual(got, one[1]) {
			t.Errorf("%s\n%v instead of %v", one[0], got, one[1])
		}
	}
}

// archive is a list of RustSec with these entries.
func archive(t *testing.T, entries ...string) []byte {
	t.Helper()
	var out bytes.Buffer
	zipped := gzip.NewWriter(&out)
	to := tar.NewWriter(zipped)
	for i, text := range entries {
		if err := to.WriteHeader(&tar.Header{Name: fmt.Sprintf("advisory-db-main/crates/x/%d.md", i), Size: int64(len(text)), Mode: 0o644}); err != nil {
			t.Fatal(err)
		}
		if _, err := to.Write([]byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(to.Close(), zipped.Close()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// @relation(REV-078, scope=function)
func TestRustSecAsRecorded(t *testing.T) {
	cases := recipe.Cases[struct {
		List    []string
		Entries json.RawMessage
		Locks   [][2]json.RawMessage
		Fits    [][3]any
	}](t, "testdata/rustsec.json")
	packed := archive(t, cases.List...)
	known, err := readAdvisories(packed)
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string][][]any{}
	for name, all := range known {
		for _, one := range all {
			entries[name] = append(entries[name], []any{one.id, one.title, append([]string{}, one.patched...), append([]string{}, one.unaffected...), one.unsound,
				append([]string{}, one.systems...), append([]string{}, one.aliases...)})
		}
	}
	same(t, "entries", entries, cases.Entries)
	folder := t.TempDir()
	list, file := filepath.Join(folder, "list"), filepath.Join(folder, "Cargo.lock")
	if err := os.WriteFile(list, packed, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, one := range cases.Locks {
		var body string
		_ = json.Unmarshal(one[0], &body)
		if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		if code, err := compareRust([]string{list, file}, &out); code != 0 || err != nil {
			t.Fatal(code, err)
		}
		var got any
		found := [][]any{}
		for line := range strings.Lines(out.String()) {
			var hit struct {
				Package, Version, ID string
				Line                 int
			}
			if err := json.Unmarshal([]byte(line), &hit); err != nil {
				t.Fatal(err)
			}
			found = append(found, []any{hit.Package, hit.Version, hit.Line, hit.ID})
			if got = found; hit.ID == "" {
				got = "unread"
			}
		}
		if got == nil {
			got = found
		}
		same(t, body, got, one[1])
	}
	for _, one := range cases.Fits {
		own, _, err := readVersion(one[0].(string))
		var got any
		if err == nil {
			if fits, problem := matches(own, readRequirements(one[1].(string))); problem == nil {
				got = fits
			}
		}
		if got != one[2] {
			t.Errorf("%v %v: %v instead of %v", one[0], one[1], got, one[2])
		}
	}
}

// commits of a recipe, in which a large file is only written as what is repeated.
func commits(t *testing.T, raw []struct {
	Files []struct {
		recipe.File
		Times int
	}
	Parents []int
}) []recipe.Commit {
	t.Helper()
	var all []recipe.Commit
	for _, one := range raw {
		made := recipe.Commit{Parents: one.Parents}
		for _, file := range one.Files {
			if file.Times > 0 {
				data := strings.Repeat(*file.Data, file.Times)
				file.Data = &data
			}
			made.Files = append(made.Files, file.File)
		}
		all = append(all, made)
	}
	return all
}

// @relation(REV-060, REV-062, scope=function)
func TestAnalysersOfAdditionalRulesHaveToBeSwitchedOn(t *testing.T) {
	data := "x\n"
	folder, names := recipe.Build(t, []recipe.Commit{{Files: []recipe.File{{Path: "a", Data: &data}}}, {Files: []recipe.File{{Path: "a.vhd", Data: &data}, {Path: "a.ino", Data: &data}}, Parents: []int{0}}})
	s, err := snapshot.Open(t.Context(), folder, names[0], names[1], snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for packs, want := range map[string][]string{"": nil, "vhdl": {"ghdl a.vhd"}, "arduino embedded": {"cppcheck a.ino"}, "kicad": nil} {
		var got []string
		if _, err := Run(t.Context(), s, func(_ context.Context, number int, files map[string][]byte) ([]Row, error) {
			for name := range files {
				got = append(got, All[number].Name+" "+name)
			}
			return nil, nil
		}, strings.Fields(packs)); err != nil || !slices.Equal(got, want) {
			t.Errorf("%q: %v %v", packs, got, err)
		}
	}
}

func TestReviewsAsRecorded(t *testing.T) {
	cases := recipe.Cases[[]struct {
		Recipe []struct {
			Files []struct {
				recipe.File
				Times int
			}
			Parents []int
		}
		Names []string
		View  struct {
			Base, Since *int
			Head        int
			Ignore      []string
		}
		Packs []string
		Calls []struct {
			Number int
			Files  map[string]string
			Rows   [][]any
			Error  string
		}
		Reports json.RawMessage
	}](t, "testdata/reviews.json")
	folder, names := recipe.Build(t, commits(t, cases[0].Recipe))
	if !slices.Equal(names, cases[0].Names) {
		t.Fatal("other commits than in the cases")
	}
	for i, one := range cases[1:] {
		options := snapshot.Options{Ignore: one.View.Ignore}
		if one.View.Since != nil {
			options.Since = names[*one.View.Since]
		}
		s, err := snapshot.Whole(t.Context(), folder, names[one.View.Head], options)
		if one.View.Base != nil {
			s, err = snapshot.Open(t.Context(), folder, names[*one.View.Base], names[one.View.Head], options)
		}
		if err != nil {
			t.Fatal(err)
		}
		calls := one.Calls
		made, err := Run(t.Context(), s, func(_ context.Context, number int, files map[string][]byte) ([]Row, error) {
			if len(calls) == 0 {
				t.Fatal("one call more than in the cases")
			}
			call := calls[0]
			calls = calls[1:]
			given := map[string]string{}
			for path, data := range files {
				given[latin(path)] = kept(latin(string(data)))
			}
			if number != call.Number || !maps.Equal(given, call.Files) {
				t.Errorf("%d: %d %v instead of %d %v", i, number, given, call.Number, call.Files)
			}
			var found []Row
			for _, row := range call.Rows {
				found = append(found, Row{recipe.Path(row[0].(string)), int(row[1].(float64)), row[2].(string), row[3].(string)})
			}
			switch call.Error {
			case "":
				return found, nil
			case "missing":
				return nil, ErrNotInstalled
			}
			return nil, &OutputError{call.Error}
		}, one.Packs)
		if err != nil || len(calls) > 0 {
			t.Fatal(i, err, calls)
		}
		got := [][]any{}
		for _, one := range made {
			messages := [][]any{}
			for _, message := range one.Messages {
				messages = append(messages, []any{latin(message.Path), message.Line, message.Rule, message.Text})
			}
			got = append(got, []any{one.Tool, one.Files, one.State, messages})
		}
		same(t, fmt.Sprint("review ", i), got, one.Reports)
	}
}

func TestOtherErrorsEndTheReview(t *testing.T) {
	data := "a\n"
	folder, names := recipe.Build(t, []recipe.Commit{{Files: []recipe.File{{Path: "a.py", Data: &data}}}})
	s, err := snapshot.Whole(t.Context(), folder, names[0], snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ended := errors.New("the connection has ended")
	if _, err := Run(t.Context(), s, func(context.Context, int, map[string][]byte) ([]Row, error) { return nil, ended }, nil); !errors.Is(err, ended) {
		t.Error(err)
	}
	if (report.Report{State: "failed: x"}).Failed() != true {
		t.Error("a failed report")
	}
}

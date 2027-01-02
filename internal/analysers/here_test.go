package analysers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

// TestMain is also the program for our own small analysers, as clawdigger-checkers is.
func TestMain(m *testing.M) {
	if code, known := Tool(os.Args[1:], os.Stdout, os.Stderr); known {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

// numberOf the first analyser with this name.
func numberOf(name string) int {
	return slices.IndexFunc(All, func(one Analyser) bool { return one.Name == name })
}

// program puts a shell script in the place of a program.
func program(t *testing.T, name, script string) {
	t.Helper()
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, name), []byte("#!/bin/sh\n"+script), 0o700); err != nil { //nolint:gosec // it has to run
		t.Fatal(err)
	}
	t.Setenv("PATH", folder+":/usr/bin:/bin")
}

func TestOwnProgramsRunAsProcesses(t *testing.T) {
	lists := t.TempDir()
	if err := os.Mkdir(filepath.Join(lists, "rustsec"), 0o700); err != nil {
		t.Fatal(err)
	}
	list := filepath.Join(lists, "rustsec", "list")
	entry := "```toml\n[advisory]\nid = \"R-1\"\npackage = \"time\"\n[versions]\npatched = [\">= 0.2\"]\n```\n\n# Segfault\n"
	if err := os.WriteFile(list, archive(t, entry), 0o600); err != nil {
		t.Fatal(err)
	}
	lock := []byte("[[package]]\nname = \"time\"\nversion = \"0.1.0\"\nsource = \"sparse+https://index.crates.io/\"\n")
	workflow := []byte("jobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n      - run: cross test --target aarch64-a-linux\n")
	for _, one := range []struct {
		name  string
		files map[string][]byte
		want  []Row
	}{
		{"syntax", map[string][]byte{"\xff b/-a.json": []byte("{\n"), "a.yml": []byte("a: 1\n")}, []Row{{"\xff b/-a.json", 2, "syntax", "Expecting property name enclosed in double quotes"}}},
		{"emulation", map[string][]byte{"a.yml": workflow}, []Row{{"a.yml", 5, "emulated-arm64", fmt.Sprintf(emulationText, "this program for arm64 runs")}}},
		{"RustSec", map[string][]byte{"ä/Cargo.lock": lock}, []Row{{"ä/Cargo.lock", 3, "R-1", `{"file": "./\u00e4/Cargo.lock", "line": 3, "package": "time", ` +
			`"version": "0.1.0", "id": "R-1", "title": "Segfault", "fixed": [">= 0.2"], "systems": [], "aliases": [], "unsound": false}`}}},
	} {
		if found, err := CheckHere(t.Context(), numberOf(one.name), one.files, lists); err != nil || !slices.Equal(found, one.want) {
			t.Errorf("%s: %+v, %v", one.name, found, err)
		}
	}
	if err := os.WriteFile(list, []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	var unusable *OutputError
	if _, err := CheckHere(t.Context(), numberOf("RustSec"), map[string][]byte{"Cargo.lock": lock}, lists); !errors.As(err, &unusable) ||
		!strings.HasPrefix(unusable.Text, "exit code 2: the list cannot be read") {
		t.Error(err)
	}
	if _, err := CheckHere(t.Context(), numberOf("syntax"), map[string][]byte{"a.json": bytes.Repeat([]byte("1"), 4301)}, lists); err == nil ||
		!strings.HasPrefix(err.Error(), "exit code 1: ./a.json: Exceeds the limit (4300 digits)") {
		t.Error(err)
	}
}

func TestBrokenLists(t *testing.T) {
	whole := archive(t, "no entry")
	for _, data := range [][]byte{nil, []byte("no archive"), whole[:len(whole)/2], whole} {
		if _, err := readAdvisories(data); err == nil || !strings.HasPrefix(err.Error(), "the list ") {
			t.Errorf("%.20q: %v", data, err)
		}
	}
}

// @relation(REV-062, scope=function)
func TestVHDLWithAnyStandard(t *testing.T) {
	// Only the version of 1993 can read this one.
	program(t, "ghdl", `case "$2 $4" in
"--std=93 ./a.vhd") exit 0;;
*c.vhd) echo "no license" >&2; exit 3;;
*) echo "x"; echo "$4:7:1:error: wrong in $2"; exit 1;;
esac`)
	found, err := CheckHere(t.Context(), numberOf("ghdl"), map[string][]byte{"a.vhd": nil, "b.vhd": nil}, "")
	if want := []Row{{"b.vhd", 7, "syntax", "wrong in --std=08"}}; err != nil || !slices.Equal(found, want) {
		t.Error(found, err)
	}
	if _, err := CheckHere(t.Context(), numberOf("ghdl"), map[string][]byte{"c.vhd": nil}, ""); err == nil || !strings.Contains(err.Error(), "ghdl, exit code 3: no license") {
		t.Error(err)
	}
}

func TestHowProgramsAreCalled(t *testing.T) {
	program(t, "zsh", `[ "$#" = 3 ] && grep -q xxxxxxxxxx "$3" && echo "$3:1: $(pwd | grep -c source)" >&2; exit 1`)
	files := map[string][]byte{"a b.zsh": []byte("# shellcheck disable=x"), "-c/b.zsh": []byte("# shellcheck disable=x")}
	found, err := CheckHere(t.Context(), numberOf("zsh"), files, "")
	if want := []Row{{"-c/b.zsh", 1, "syntax", "1"}, {"a b.zsh", 1, "syntax", "1"}}; err != nil || !slices.Equal(found, want) {
		t.Error(found, err)
	}
	program(t, "ast-grep", `for last; do case "$last" in --rule=*) cmp "${last#--rule=}" `+absolute(t, "go.yml")+` && echo "[]";; esac; done`)
	if found, err := CheckHere(t.Context(), len(All)-1, map[string][]byte{"a.go": nil}, ""); err != nil || len(found) > 0 {
		t.Error(found, err)
	}
}

func absolute(t *testing.T, file string) string {
	t.Helper()
	full, err := filepath.Abs(file)
	if err != nil {
		t.Fatal(err)
	}
	return "'" + full + "'"
}

func TestWhatGoesWrong(t *testing.T) {
	file := map[string][]byte{"a.py": nil}
	for _, one := range []struct {
		script string
		files  map[string][]byte
		want   string
	}{
		{"echo ' no ' >&2; exit 2", file, "exit code 2: no"},
		{"kill -9 $$", file, "exit code -9: "},
		{"echo x", file, "unreadable output: Expecting value: line 1 column 1 (char 0)"},
		{"head -c 200000001 /dev/zero", file, "the output is too long"},
		{"echo '[]'", map[string][]byte{"../a.py": nil}, "unsafe path: ../a.py"},
		{"echo '[]'", map[string][]byte{"b/../a.py": nil}, "unsafe path: b/../a.py"},
		{"echo '[]'", map[string][]byte{"/a.py": nil}, "unsafe path: /a.py"},
		{"echo '[]'", map[string][]byte{"": nil}, "unsafe path: "},
		{"echo '[]'", map[string][]byte{"a": nil, "a/b": nil}, "mkdirat a: file exists"},
	} {
		program(t, "ruff", one.script)
		_, err := CheckHere(t.Context(), 0, one.files, "")
		var unusable *OutputError
		if !errors.As(err, &unusable) || unusable.Text != one.want {
			t.Errorf("%s: %v instead of %s", one.script, err, one.want)
		}
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := CheckHere(t.Context(), 0, file, ""); !errors.Is(err, ErrNotInstalled) {
		t.Error(err)
	}
	if got := string(Answer(t.Context(), Job(0, file), "")); got != `{"missing": true}` {
		t.Error(got)
	}
	for _, job := range []string{"", "{}", `{"number": -1, "files": {}}`, `{"number": 99, "files": {}}`, `{"number": 0, "files": {"a": "?"}}`, `{"number": 0, "files": {"a": 1}}`, `{"number": 1.5, "files": {}}`} {
		if got := string(Answer(t.Context(), []byte(job), "")); !strings.HasPrefix(got, `{"error": "`) {
			t.Errorf("%s: %s", job, got)
		}
	}
}

func TestEverythingEndsWithTheJob(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "mark")
	program(t, "ruff", "(sleep 1; echo x >'"+mark+"') & sleep 100")
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, err := CheckHere(ctx, 0, map[string][]byte{"a.py": nil}, ""); !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
	time.Sleep(1300 * time.Millisecond)
	if _, err := os.Stat(mark); err == nil {
		t.Error("a process is left")
	}
}

func TestAnswerIsJSON(t *testing.T) {
	answer := Answer(t.Context(), Job(numberOf("syntax"), map[string][]byte{"\xff\u2028\U0001f980.json": []byte("[")}), "")
	if !json.Valid(answer) || !strings.Contains(string(answer), `[["\udcff\u2028\ud83e\udd80.json", 1, "syntax", "Expecting value"]]`) {
		t.Errorf("%s", answer)
	}
}

// oxlint writes its messages in another order on every run.
func TestMessagesOfOxlintAreSorted(t *testing.T) {
	message := func(file string, line int, text string) string {
		return fmt.Sprintf(`{"filename": %q, "labels": [{"span": {"line": %d}}], "code": "c", "message": %q}`, file, line, text)
	}
	a, b, c, d := message("a.js", 2, "x"), message("a.js", 10, "a"), message("a.js", 10, "b"), message("b.js", 1, "x")
	for _, order := range [][]string{{a, b, c, d}, {d, c, b, a}, {c, a, d, b}} {
		program(t, "oxlint", "echo '{\"diagnostics\": ["+strings.Join(order, ",")+"]}'")
		rows, err := CheckHere(t.Context(), numberOf("oxlint"), map[string][]byte{"a.js": nil, "b.js": nil}, "")
		if want := []Row{{"a.js", 2, "c", "x"}, {"a.js", 10, "c", "a"}, {"a.js", 10, "c", "b"}, {"b.js", 1, "c", "x"}}; err != nil || !slices.Equal(rows, want) {
			t.Errorf("%v %v", rows, err)
		}
	}
}

// The library does not export where an error is. If this fails after an update of it, see stateOf.
func TestPlaceInYAML(t *testing.T) {
	reader := yaml.NewDecoder(strings.NewReader("a: 1\nb: 2\nc: @x\n"))
	if err := reader.Decode(new(yaml.Node)); err == nil {
		t.Fatal("no error")
	}
	if line, at, kind := stateOf(reader, "problem_mark", "line"), stateOf(reader, "problem_mark", "index"), stateOf(reader, "error"); line != 2 || at != 13 || kind != scannerError {
		t.Error(line, at, kind)
	}
	reader = yaml.NewDecoder(strings.NewReader("[a, b"))
	if err := reader.Decode(new(yaml.Node)); err == nil || stateOf(reader, "error") != parserError {
		t.Error(err, stateOf(reader, "error"))
	}
	if stateOf(reader, "gone") != 0 || stateOf(reader, "error", "gone") != 0 || stateOf(reader, "problem") != 0 {
		t.Error("something that is not there")
	}
}

// Nobody has to wait long for a hostile file, and the program does not end with it.
func TestHostileFiles(t *testing.T) {
	long := func(text string) string { return strings.Repeat(text, MaxFile/len(text)) }
	aliases := "a0: &a0 {x: 1}\n"
	for i := 1; i < 40; i++ {
		aliases += fmt.Sprintf("a%d: &a%d {a: *a%d, b: *a%d, c: *a%d}\n", i, i, i-1, i-1, i-1)
	}
	job := "jobs:\n  a:\n    runs-on: ubuntu-latest\n"
	started := time.Now()
	for _, one := range []struct{ tool, name, text string }{
		{"syntax", "a.json", long("[")}, {"syntax", "a.json", long(`{"a":`)}, {"syntax", "a.json", `"` + long(`\"`)}, {"syntax", "a.json", long("\\\"//\\\n")},
		{"syntax", "a.json", "/* " + long("/*")}, {"syntax", "a.json", "//\n[" + long(",  ")}, {"syntax", "a.yml", long("[")}, {"syntax", "a.yml", long("- ")},
		{"syntax", "a.yml", long("*a\n")}, {"syntax", "a.xml", long("<a>")}, {"syntax", "a.xml", "<a " + long("<!--")},
		{"syntax", "a.xml", "<!DOCTYPE a [" + strings.Repeat("<!ENTITY b '&b;&c;'><!ENTITY c '&b;'>", 9) + "]><a>&b;</a>"},
		{"emulation", "a.yml", aliases + job + "    strategy: {matrix: {include: [*a39]}}\n    steps: [{run: x}]\n"},
		{"emulation", "a.yml", job + "    strategy: {matrix: {include: [&a {x: *a, y: *a}]}}\n    steps: [{run: x}]\n"},
		{"emulation", "a.yml", job + "    env: {A: " + strings.Repeat("x", 1_000_000) + "}\n    steps: [{run: '" + strings.Repeat("$A ", 300_000) + "'}]\n"},
		{"rustsec", "a", "a = " + long("[")}, {"rustsec", "a", long("a.")}, {"rustsec", "a", "a = " + long("{a = ")}, {"rustsec", "a", "version = " + long(`"  `)},
		{"rustsec", "a", "a = " + long("1")}, {"rustsec", "a", long("[[a]]\n[a.b]\n")},
	} {
		file := filepath.Join(t.TempDir(), one.name)
		if err := os.WriteFile(file, []byte(one.text), 0o600); err != nil {
			t.Fatal(err)
		}
		arguments := []string{one.tool, file}
		if one.tool == "rustsec" {
			arguments = []string{one.tool, "gone", file}
		}
		var out, problem bytes.Buffer
		if code, known := Tool(arguments, &out, &problem); code != 0 || !known {
			t.Errorf("%s %.40q: %d %.200s", one.name, one.text, code, &problem)
		}
	}
	if took := time.Since(started); took > time.Minute {
		t.Error("too slow:", took)
	}
}

// Small files that would otherwise cost a lot of memory or end the check.
func TestWorkflowsThatWantTooMuch(t *testing.T) {
	var aliases strings.Builder
	aliases.WriteString("on: push\njobs:\n  a:\n    strategy:\n      matrix:\n        x0: &x [" + strings.Repeat("1,", 5000) + "1]\n")
	for i := range 20_000 {
		fmt.Fprintf(&aliases, "        x%d: *x\n", i+1)
	}
	aliases.WriteString("    runs-on: ubuntu-latest\n    steps: [{run: docker run --platform linux/arm64 a}]\n")
	// The comment has line breaks that only YAML knows, so the last step stands on a line that the file does not have.
	folded := "on: push\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: docker/setup-qemu-action@v3\n      # " + strings.Repeat("\u2028# ", 50) +
		"\n      - run: >\n          docker run\n          --platform linux/arm64 a\n"
	for name, text := range map[string]string{"aliases": aliases.String(), "other line breaks": folded, "only CR": strings.ReplaceAll(folded, "\n", "\r")} {
		started := time.Now()
		if found := emulated([]byte(text)); name == "other line breaks" && len(found) == 0 {
			t.Error("the test does not reach what it is for")
		}
		if took := time.Since(started); took > 20*time.Second {
			t.Error(name, took)
		}
	}
}

func FuzzCrates(f *testing.F) {
	for _, text := range []string{"[[package]]\nname = \"a\"\nversion = '1' # c\n", "package = [{name = 'a', version = '1'}]\n"} {
		f.Add(text)
	}
	f.Fuzz(func(t *testing.T, text string) {
		crates, err := cratesIn([]byte(text))
		for _, one := range crates {
			if err == nil && (one.line < 1 || one.line > strings.Count(text, "\n")+1) {
				t.Error(one)
			}
		}
	})
}

func FuzzOutputs(f *testing.F) {
	data, err := os.ReadFile("testdata/outputs.json")
	if err != nil {
		f.Fatal(err)
	}
	var real []struct {
		Number       int
		Out, Problem string
	}
	if err := json.Unmarshal(data, &real); err != nil {
		f.Fatal(err)
	}
	for _, one := range real {
		f.Add(one.Number, one.Out, one.Problem)
	}
	f.Fuzz(func(t *testing.T, number int, out, problem string) {
		if number < 0 || number >= len(All) {
			return
		}
		found := &rows{source: []string{"{source}"}}
		err := All[number].read(out, problem, 0, found)
		var unusable *OutputError
		if err != nil && !errors.As(err, &unusable) {
			t.Error(err)
		}
		for _, row := range found.found {
			if row.Path == "" {
				t.Errorf("%+v", row)
			}
		}
	})
}

func FuzzSyntax(f *testing.F) {
	f.Add(".json", "// c\n{\"a\": [1,],}")
	f.Add(".yml", "a: &b [*c, x?y]\n--- |\n b\n")
	f.Add(".xml", "<?xml version='1.0'?><!DOCTYPE a [<!ENTITY b '&#60;c/>'>]><a b:c='&b;' xmlns:b='x'>&b;]]</a>")
	f.Fuzz(func(t *testing.T, end, text string) {
		var out bytes.Buffer
		if err := checkSyntax("a"+end, []byte(text), &out); dataFiles[end] != nil && err != nil && !strings.Contains(err.Error(), "digits") {
			t.Error(err)
		}
		if out.Len() > 0 && !json.Valid(out.Bytes()) {
			t.Error(out.String())
		}
		for _, one := range emulated([]byte(text)) {
			if one.line < 1 {
				t.Error(one)
			}
		}
	})
}

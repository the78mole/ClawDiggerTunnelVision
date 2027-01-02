package kicad

// @relation(REV-061, scope=file)

import (
	"crypto/sha256"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/recipe"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/report"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

// kept is the form in which the cases in testdata have long texts. The last version in Python wrote them down. They are fixed examples
// now and must not change.
func kept(text string) string {
	if count := utf8.RuneCountInString(text); count > 250 {
		return fmt.Sprintf("%d %x", count, sha256.Sum256([]byte(text)))
	}
	return text
}

func said(path string, old *string, now string) string {
	var before *[]byte
	if old != nil {
		data := []byte(*old)
		before = &data
	}
	lines, err := describe(path, path, before, []byte(now))
	if err != nil {
		return "error: " + err.Error()
	}
	return strings.Join(lines, "\n")
}

func same(t *testing.T, number int, got, want string) {
	t.Helper()
	if kept(got) != want {
		t.Errorf("%d:\n%.3000s\ninstead of\n%s", number, got, want)
	}
}

func TestRandomFilesAsRecorded(t *testing.T) {
	cases := recipe.Cases[[]struct {
		Letters         string
		Words           []string
		Path, New, Said string
		Old             *string
	}](t, "testdata/random.json")
	words := map[rune]string{}
	for i, letter := range []rune(cases[0].Letters) {
		words[letter] = cases[0].Words[i]
	}
	text := func(code string) string {
		var found []string
		for _, letter := range code {
			found = append(found, words[letter])
		}
		return strings.Join(found, " ")
	}
	for i, one := range cases[1:] {
		if one.Old != nil {
			old := text(*one.Old)
			one.Old = &old
		}
		same(t, i, said(one.Path, one.Old, text(one.New)), one.Said)
	}
}

// pieces of a file: a text, and how often it is there. Its number stands for the "#".
type pieces [][2]any

func (p pieces) text() string {
	var out strings.Builder
	for _, one := range p {
		text, times := one[0].(string), int(one[1].(float64))
		if times == 1 {
			out.WriteString(text)
			continue
		}
		for number := range times {
			out.WriteString(strings.ReplaceAll(text, "#", strconv.Itoa(number)))
		}
	}
	return out.String()
}

func TestFilesAsRecorded(t *testing.T) {
	for i, one := range recipe.Cases[[]struct {
		Path, Said string
		Old, New   pieces
	}](t, "testdata/files.json") {
		var old *string
		if one.Old != nil {
			text := one.Old.text()
			old = &text
		}
		same(t, i, said(one.Path, old, one.New.text()), one.Said)
	}
}

func shown(paths []string) []string {
	found := []string{}
	for _, path := range paths {
		found = append(found, snapshot.Shown(path))
	}
	return found
}

func TestChangesAsRecorded(t *testing.T) {
	cases := recipe.Cases[struct {
		Recipe  []recipe.Commit
		Names   []string
		Changes []struct {
			View struct {
				Base, Since  *int
				Head         int
				Ignore, Only []string
			}
			Touched, Left, Ignore []string
			Lines                 string
			Size                  int
			Report                *report.Report
		}
		Described [][2]any
	}](t, "testdata/changes.json")
	folder, names := recipe.Build(t, cases.Recipe)
	if !reflect.DeepEqual(names, cases.Names) {
		t.Fatal("other commits than in the cases")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for i, one := range cases.Changes {
		options := snapshot.Options{Ignore: one.View.Ignore, Only: one.View.Only}
		if one.View.Since != nil {
			options.Since = names[*one.View.Since]
		}
		var s *snapshot.Snapshot
		var err error
		if one.View.Base == nil {
			s, err = snapshot.Whole(t.Context(), folder, names[one.View.Head], options)
		} else {
			s, err = snapshot.Open(t.Context(), folder, names[*one.View.Base], names[one.View.Head], options)
		}
		must(err)
		change, err := Read(s)
		must(err)
		size, err := change.Size()
		must(err)
		left, err := change.Snapshot.TouchedFiles()
		must(err)
		if change.Report != nil {
			for i := range change.Report.Messages {
				change.Report.Messages[i].Path = snapshot.Shown(change.Report.Messages[i].Path)
			}
		}
		got := []any{shown(change.TouchedFiles), kept(strings.Join(change.Lines, "\n")), size, shown(left), shown(change.Snapshot.Ignore), change.Report}
		want := []any{one.Touched, one.Lines, one.Size, one.Left, one.Ignore, one.Report}
		for k := range got {
			if !reflect.DeepEqual(got[k], want[k]) {
				t.Errorf("%d, %d:\n%q\ninstead of\n%q", i, k, got[k], want[k])
			}
		}
		if len(s.Ignore) != len(one.View.Ignore) {
			t.Error("the given snapshot has changed")
		}
	}
	for _, one := range cases.Described {
		if got := IsDescribed(one[0].(string)); got != one[1].(bool) {
			t.Errorf("%q: %v", one[0], got)
		}
	}
}

func TestNumbersAndTextsAsRecorded(t *testing.T) {
	cases := recipe.Cases[struct {
		Numbers   [][2]any
		Distances string
		Edges     [][3]string
		Texts     [][3]string
	}](t, "testdata/values.json")
	value := func(text string) float64 {
		found, err := strconv.ParseFloat(text, 64)
		if err != nil {
			t.Error(err)
		}
		return found
	}
	for _, one := range cases.Numbers {
		got, ok := number(one[0].(string))
		want, expected := one[1].([]any)
		if ok != expected {
			t.Errorf("%.50q: %v", one[0], ok)
		} else if ok {
			exact := value(strings.TrimPrefix(want[0].(string), "-"))
			if want[0].(string)[0] == '-' {
				exact = -exact
			}
			if math.Float64bits(got) != math.Float64bits(exact) && !math.IsNaN(got) || general(got) != want[1] || fixed(got) != want[2] {
				t.Errorf("%.50q: %v %s %s instead of %.60v", one[0], got, general(got), fixed(got), want)
			}
		}
	}
	// The form of float.hex.
	hex := func(value float64) string {
		text := strconv.FormatFloat(value, 'x', 13, 64)
		mantissa, exponent, _ := strings.Cut(text, "p")
		power, _ := strconv.Atoi(exponent)
		return fmt.Sprintf("%sp%+d", mantissa, power)
	}
	at := func(number int) float64 { return float64(number%10007) / 1000 }
	var distances []string
	for i := range 20_000 {
		distances = append(distances, hex(distance(at(i*7919)-at(i*104729), at(i*31)-at(i*5))))
	}
	for i, one := range distances {
		if one == "0x0.0000000000000p+0" {
			distances[i] = "0x0.0p+0"
		}
	}
	if got := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(distances, "\n")))); got != cases.Distances {
		t.Error("other distances")
	}
	for _, one := range cases.Edges {
		if got := distance(value(one[0]), value(one[1])); got != value(one[2]) && !(math.IsInf(got, 1) && one[2] == "inf") {
			t.Errorf("%v: %x", one, got)
		}
	}
	for _, one := range cases.Texts {
		if short(one[0]) != one[1] || quoted(one[0]) != one[2] {
			t.Errorf("%q: %q %s instead of %q %s", one[0], short(one[0]), quoted(one[0]), one[1], one[2])
		}
	}
}

// What a small file multiplies has to end in time, with a description or with an error.
func TestLargeFiles(t *testing.T) {
	const size = 50_000
	many := func(text string) string { return pieces{{text, float64(size)}}.text() }
	long := strings.Repeat("n", 1_000_000)
	pins := func(place string) string {
		return "(kicad_sch (sheet (uuid s)" + many("(pin p# (at "+place+" 0))") + ")"
	}
	pad := func(size string) string {
		return "(kicad_pcb (footprint F (uuid f) (pad 1 " + many("(size "+size+")") + ")))"
	}
	const sch, pcb, none = "a.kicad_sch", "a.kicad_pcb", ""
	for name, one := range map[string]struct{ path, old, text, want string }{
		"pins of a large symbol": {sch, none, `(kicad_sch (lib_symbols (symbol "S" (symbol "S_1_1" ` + many("(pin input (number #))") + ")))" +
			many(`(symbol (lib_id "S"))`) + ")", "error: too much"},
		"units of a large symbol": {sch, none, `(kicad_sch (lib_symbols (symbol "S" ` + many(`(symbol "S_#_1" (pin))`) + "))" +
			many(`(symbol (lib_id "S") (unit #))`) + ")", "schematic"},
		"a long name of a sheet": {sch, none, "(kicad_sch (sheet (uuid " + long + ") " + many("(pin #)") + "))", "error: too much"},
		"a long name of a net":   {pcb, none, "(kicad_pcb (net 1 " + long + ")" + many("(via (net 1))") + ")", "error: too much"},
		"labels on parallel wires": {sch, none, "(kicad_sch " + many("(wire (pts (xy 0 0) (xy 9999999 0)))") + many("(junction (at # 0))") +
			many("(wire (pts (xy 7 #) (xy 7 9999999)))") + many("(junction (at 7 #))") + ")", "schematic"},
		"wires with a slope":       {sch, none, "(kicad_sch " + many("(wire (pts (xy 0 0) (xy # 1)))") + many("(junction (at # 0))") + ")", "error: too much"},
		"a net that falls apart":   {sch, pins("0") + ")", pins("#") + ")", "schematic"},
		"a net with many names":    {sch, pins("0") + many("(label l#)") + ")", pins("#") + ")", "error: too much"},
		"many shapes of a pad":     {pcb, pad("#"), pad("#.5"), "board"},
		"brackets":                 {sch, none, strings.Repeat("(", 5_000_000), "error: line 1: bracket"},
		"a file that is too large": {sch, none, strings.Repeat(" ", maxFile+1), "error: the file is too large"},
	} {
		t.Run(name, func(t *testing.T) {
			var old *string
			if one.old != "" {
				old = &one.old
			}
			start := time.Now()
			if got := said(one.path, old, one.text); !strings.HasPrefix(got, one.want) {
				t.Errorf("%.300s", got)
			}
			if took := time.Since(start); took > 3*time.Minute {
				t.Error("took", took)
			}
		})
	}
}

// FuzzDescribe gets both states of a file. There has to be a description or a reason why there is none.
func FuzzDescribe(f *testing.F) {
	f.Add("(kicad_sch (version 1))", `(kicad_sch (version 2) (lib_symbols (symbol "S" (symbol "S_1_1" (pin power_in line (at 0 1 90) (name "G") (number 1)))))
(symbol (lib_id "S") (at 1 1 90) (mirror x) (unit 1) (uuid a) (property "Reference" "R1")) (wire (pts (xy 0 0) (xy 1 2))) (label "N" (at 0.5 1))
(no_connect (at 0 0)) (sheet (at 1 1) (uuid b) (property "Sheetname" "s") (pin "p" input (at 1 1))) (text "x"))`)
	f.Add(`(kicad_pcb (net 1 "N") (footprint "F" (layer "F.Cu") (uuid a) (at 1 1 90) (pad "1" smd rect (at 0 0 90) (size 1 1) (net 1 "N"))))`,
		`(kicad_pcb (net 1 "N") (footprint "F" (layer "F.Cu") (uuid a) (at 1 1 90) (fp_text reference "R1") (fp_line (start 0 0) (end 1 1) (layer "F.SilkS"))
(pad "1" smd rect (at 0 0 90) (size 1 2) (net 1 "N"))) (segment (start 0 0) (end 3 4) (width 0.2) (layer "F.Cu") (net 1)) (via (at 0 0) (size 1) (drill 0.5) (net 1))
(zone (net 1) (uuid z) (polygon (pts (xy 0 0) (xy 1 1)))) (gr_line (start 0 0) (end 9 9) (layer "Edge.Cuts")) (setup (x 1)))`)
	f.Fuzz(func(t *testing.T, old, now string) {
		for _, path := range []string{"a.kicad_sch", "a.kicad_pcb"} {
			if got := said(path, &old, now); !utf8.ValidString(got) || !strings.HasPrefix(got, "error: ") && !strings.Contains(got, ":\n  ") {
				t.Errorf("%q", got)
			}
		}
	})
}

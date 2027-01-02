package python

import (
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestUnits(t *testing.T) {
	program, err := Parse("class A:\n    @a\n    def f(self):\n        def g(): pass\n        return 1\n\n    async def h(self): pass\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []Unit{{"A", 1, 7, 1, true, 2}, {"A.h", 7, 7, 7, false, 0}, {"A.f", 3, 5, 2, false, 1}, {"A.f.g", 4, 4, 4, false, 0}}
	if got := program.Units(); !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
}

func TestLists(t *testing.T) {
	for source, want := range map[string]map[string][]string{
		`f(x=['a', r'\d' "b", 1, None, '\x41\n'])`: {"x": {"a", `\db`, "A\n"}},
		"f(x=['a'], b=f(x=['deeper']))":            {"x": {"deeper"}},
		"f(x=['a'])\nf(x=['last'], y=[])":          {"x": {"last"}, "y": {}},
		"f(x=['a']); f(x='no list')":               {},
		"f(x=('a',)); f(z=[name])":                 {},
		"f(x=[name])":                              nil,
		"f(x=[1 + 2])":                             nil,
		"f(x=[-1, 1 + 2j, {1: 2}, {'a'}, set()])":  {"x": {}},
	} {
		program, err := Parse(source)
		if err != nil {
			t.Error(source, err)
			continue
		}
		if got, err := program.Lists("x", "y"); (err != nil) != (want == nil) || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v %v", source, got, err)
		}
	}
}

// Everything that can be nested has an end, and no small file takes long.
func TestHostilePrograms(t *testing.T) {
	const count = 100_000
	repeated := func(parts ...string) string { // the first and the last one many times, those between them once
		return strings.Repeat(parts[0], count) + strings.Join(parts[1:len(parts)-1], "") + strings.Repeat(parts[len(parts)-1], count)
	}
	for _, source := range []string{
		repeated("(", "1", ")"), repeated("[", "]"), repeated("{", "}"), repeated("{1:", "1", "}"), repeated("f(", ")"), repeated("a[", "1", "]"), repeated(`f"{`, "1", `}"`),
		repeated("not ", "1", ""), repeated("-", "1", ""), repeated("lambda:", "1", ""), repeated("1 if 1 else ", "1", ""), repeated("1**", "1", ""),
		"if 1: pass\n" + repeated("elif 1: pass\n", ""), "match a:\n case " + repeated("(", "a", ")") + ": pass",
	} {
		if _, err := Parse(source); err == nil {
			t.Errorf("%.40s: too deep for the interpreter", source)
		}
	}
	start := time.Now()
	for _, source := range []string{
		repeated("a+", "1", ""), repeated("a", "", ".a"), repeated("a", "", "()"), repeated("a,", "", ""), repeated("a=", "1", ""), repeated("'a'", ""), repeated("def f(): pass\n", ""),
		"match a:\n case " + repeated("a|", "b: pass", ""), "with (" + repeated("a,", "): pass", ""), repeated("match(a)\n", ""), "'" + repeated(`\x41`, "'", ""),
	} {
		if program, err := Parse(source); err == nil {
			program.Units()
			_, _ = program.Lists("x")
		}
	}
	for _, source := range []string{"'", "f'", `f"{`, `\N{`, "{a:", "@a\n", "0_", "\\\n", "match ", "#", "\t"} {
		_, _ = Parse(strings.Repeat(source, count))
	}
	if took := time.Since(start); took > 5*time.Minute { // it takes seconds, but much longer with the detector for races on a slow computer
		t.Error(took)
	}
}

func FuzzParse(f *testing.F) {
	f.Add("@a\nclass A(B, c=1):\n  async def f[T](a, /, *b: int, c=1, **d) -> e:\n    return f'{a!r:{b}}' if a else [x for x in y]\n")
	f.Add("match a:\n  case [1, *_] | {'a': b, **c} if d: pass\n  case A(b=-1+2j) as e: x = y = yield\n")
	f.Add("try: pass\nexcept* a as b: del a, (b.c, d[1:2, ...])\nelse:\n\twith (a as b, c): f(*a, b=1, **c)\nfinally: type X = 0x1f\n")
	f.Fuzz(func(t *testing.T, source string) {
		text, err := Decode([]byte(source))
		if err != nil {
			return
		}
		program, err := Parse(text)
		if err != nil {
			return
		}
		lines := strings.Count(strings.ReplaceAll(text, "\r", "\n"), "\n") + 1
		for _, unit := range program.Units() {
			if unit.Top < 1 || unit.Top > unit.First || unit.First > unit.Last || unit.Last > lines || unit.Name == "" {
				t.Errorf("%+v of %d lines", unit, lines)
			}
		}
		_, _ = program.Lists("x")
	})
}

func TestLongNamesDoNotAddUp(t *testing.T) {
	var source strings.Builder
	source.WriteString("class " + strings.Repeat("ä", 100_000) + ":\n")
	for range 5_000 {
		source.WriteString("  def f(): 1\n")
	}
	program, err := Parse(source.String())
	if err != nil {
		t.Fatal(err)
	}
	size := 0
	for _, one := range program.Units() {
		size += len(one.Name)
		if !utf8.ValidString(one.Name) || len(one.Name) > maxName+10 {
			t.Fatalf("%d bytes", len(one.Name))
		}
	}
	if size == 0 || size > 20<<20 {
		t.Error(size)
	}
}

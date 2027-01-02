package requirements

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/recipe"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/recipe/cases"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/texts"
)

// The last version in Python wrote down the cases in testdata. They are fixed examples now and must not change.
//
// @relation(REV-039, REV-116, REV-133, scope=function)
func TestRepositories(t *testing.T) {
	cases.Each(t, "testdata/repositories.json", func(t *testing.T, s *snapshot.Snapshot, settings cases.Settings, told cases.Told) {
		found, err := Check(s, settings.NeedParent, settings.StatusNames(), settings.Every)
		var problem *snapshot.Error
		if errors.As(err, &problem) != told.Error || err != nil && !told.Error {
			t.Fatal(err)
		} else if err != nil {
			return
		}
		var lines []string
		for _, one := range found.Problems {
			lines = append(lines, fmt.Sprintf("%s\t%s\t%d\t%s\t%s", one.Rule, snapshot.Shown(one.Path), one.Line, strings.Join(one.Key, "|"), one.Text(settings.Texts())))
		}
		cases.Same(t, "problems", lines, told.Problems)
		cases.Same(t, "tree", found.Tree, told.Tree)
		cases.Same(t, "status", found.Status, told.Status)
		if (found.Trees != nil) != told.Trees {
			t.Error("trees")
		}
	})
}

type part struct {
	Kind, Path, Text string
	Said             any
}

func TestParts(t *testing.T) {
	all := recipe.Cases[[]part](t, "testdata/parts.json")
	lists := map[string][]string{}
	for _, one := range all[len(all)-2:] {
		for _, name := range one.Said.([]any) {
			lists[one.Kind] = append(lists[one.Kind], name.(string))
		}
	}
	bits := func(names []string, fits func(string) bool) string {
		var out strings.Builder
		for _, name := range names {
			out.WriteByte(map[bool]byte{true: '1', false: '0'}[fits(name)])
		}
		return out.String()
	}
	for _, one := range all[:len(all)-2] {
		want := one.Said.(string)
		switch one.Kind {
		case "document":
			cases.Same(t, fmt.Sprintf("%q", one.Text), nodesOfText(one.Text), want)
		case "mask": // if "project" is a number in the TOML, it chooses nothing
			found := masksIn(one.Path, one.Text)
			var got []string
			for _, masks := range [][]mask{found.include, found.exclude} {
				got = append(got, fmt.Sprintf("%s/%d", bits(lists["places"], func(path string) bool {
					for _, mask := range masks {
						if mask.matches(path) {
							return true
						}
					}
					return false
				}), len(masks)))
			}
			if strings.Join(got, " ") != want {
				t.Errorf("%q: %v instead of %s", one.Text, got, want)
			}
		case "glob":
			if got := bits(lists["names"], newGlob(one.Text).matches); got != want {
				t.Errorf("%q: %s instead of %s", one.Text, got, want)
			}
		}
	}
}

func nodesOfText(text string) (lines []string) {
	nodes, wrong := read("a", []byte(recipe.Path(text)))
	for _, one := range nodes {
		parts := []string{fmt.Sprint(one.Line), fmt.Sprint(one.LastLine), one.Kind, one.UID, one.MID, one.Title, one.Status}
		for _, relation := range one.Relations {
			parts = append(parts, fmt.Sprintf("%s>%s>%d", relation.Kind, relation.Target, relation.Line))
		}
		lines = append(lines, strings.Join(parts, "|"))
	}
	if wrong > 0 {
		lines = append(lines, fmt.Sprintf("wrong %d", wrong))
	}
	return lines
}

func TestEveryTextIsKnown(t *testing.T) {
	german := texts.New("German", nil)
	for rule, text := range Texts {
		if german.Say(text) == text {
			t.Error(rule, "has no German text")
		}
	}
}

// commit makes one file for every pair of a name and a text.
func commit(parents []int, pairs ...string) recipe.Commit {
	one := recipe.Commit{Parents: parents}
	for i := 0; i < len(pairs); i += 2 {
		one.Files = append(one.Files, recipe.File{Path: pairs[i], Data: &pairs[i+1]})
	}
	return one
}

// Small files of a stranger may not keep the service busy, or fill the memory.
func TestHostileDocuments(t *testing.T) {
	const count = 10_000
	var chain, ring, same, orphans, markers strings.Builder
	for n := range count {
		fmt.Fprintf(&chain, "[A]\nUID: C-%d\nRELATIONS:\n- TYPE: Parent\n  VALUE: C-%d\n- TYPE: Parent\n  VALUE: C-0\n", n, n+1)
		fmt.Fprintf(&ring, "[A]\nUID: R-%d\nRELATIONS:\n- TYPE: Parent\n  VALUE: R-%d\n", n, (n+1)%count)
		same.WriteString("[A]\nUID: S-1\n")
		fmt.Fprintf(&orphans, "[A]\nUID: O-%d\nTITLE: T\n", n)
		fmt.Fprintf(&markers, "# @relation(O-%d, scope=line)\n", n)
	}
	long := "[A]\nUID: " + strings.Repeat("x", 900_000) + "\nRELATIONS:\n" + strings.Repeat("- TYPE: Parent\n  VALUE: y\n", 30_000)
	folder, names := recipe.Build(t, []recipe.Commit{
		commit(nil, "a.sdoc", "[A]\nUID: 1\n"),
		commit([]int{0}, "chain.sdoc", chain.String(), "ring.sdoc", ring.String(), "same.sdoc", same.String(), "orphans.sdoc", orphans.String(), "long.sdoc", long, "a.c", markers.String()),
	})
	base := 0
	start := time.Now()
	s := cases.Open(t, folder, names, cases.View{Base: &base, Head: 1})
	settings := cases.Settings{Names: [][]string{{""}, nil, nil, nil}}
	found, err := Check(s, nil, settings.StatusNames(), true)
	if err != nil || len(found.Problems) < count {
		t.Fatal(err)
	}
	size := 0
	for _, one := range found.Problems[len(found.Problems)-count:] {
		size += len(one.Text(settings.Texts()))
	}
	if took := time.Since(start); took > 60*time.Second || size > 100_000_000 {
		t.Error(took, size)
	}
}

func FuzzRead(f *testing.F) {
	f.Add("[DOCUMENT]\nTITLE: T\n\n[REQUIREMENT]\nUID: A-1\nSTATEMENT: >>>\nx\n<<<\nRELATIONS:\n- TYPE: Parent\n  VALUE: B\n")
	f.Add("[FREETEXT]\n[/FREETEXT]\n[[A]]\r\n \nA: >>>")
	f.Fuzz(func(t *testing.T, text string) {
		lines := len(snapshot.SplitLines([]byte(text)))
		nodes, wrong := read("a", []byte(text))
		last := 0
		for _, node := range nodes {
			if node.Line <= last || node.LastLine < node.Line || node.LastLine > lines {
				t.Errorf("%+v after line %d", node, last)
			}
			last = node.LastLine
		}
		if wrong < 0 || wrong > lines {
			t.Error(wrong)
		}
		for _, marker := range markersIn(text) {
			if len(marker.UIDs) > 500 || len(marker.Scope) > 2000 {
				t.Errorf("%+v", marker)
			}
		}
		given([]rune(text[:min(len(text), 2000)]))
		masksIn("strictdoc.toml", text)
		masksIn("strictdoc_config.py", text)
		newGlob(text).matches("A-1")
	})
}

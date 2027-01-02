package scopes

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/recipe"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/recipe/cases"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/requirements"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

// The last version in Python wrote down the cases in testdata. They are fixed examples now and must not change.
//
// @relation(REV-140, scope=function)
func TestRepositories(t *testing.T) {
	cases.Each(t, "../requirements/testdata/repositories.json", func(t *testing.T, s *snapshot.Snapshot, settings cases.Settings, told cases.Told) {
		if !told.Trees {
			return
		}
		checked, err := requirements.Check(s, settings.NeedParent, settings.StatusNames(), settings.Every)
		if err != nil {
			t.Fatal(err)
		}
		problems, lines, err := Check(s, checked.Trees.After, checked.Trees.Before, settings.ScopeLimits())
		if err != nil {
			t.Fatal(err)
		}
		var found []string
		for _, one := range problems {
			found = append(found, fmt.Sprintf("%s\t%s\t%d\t%s\t%s", one.Rule, snapshot.Shown(one.Path), one.Line, strings.Join(one.Key, "|"), one.Text(settings.Texts())))
		}
		cases.Same(t, "scopes", found, told.Scopes)
		cases.Same(t, "sizes", lines, told.Sizes)
	})
}

func TestPrograms(t *testing.T) {
	for _, one := range recipe.Cases[[]struct {
		Text  string
		Said  [][]any
		Count *int
	}](t, "testdata/programs.json") {
		found := measure("a.py", []byte(recipe.Path(one.Text)))
		if found.isRead != (one.Count != nil) || found.isRead && found.functions != *one.Count {
			t.Errorf("%.100q: %+v", one.Text, found)
		}
		got := [][]any{}
		for _, units := range found.units {
			for _, unit := range units {
				got = append(got, []any{unit.Name, unit.First, unit.Last, unit.IsClass, unit.Functions, unit.above})
			}
		}
		var same [][]any
		raw, _ := json.Marshal(got)
		_ = json.Unmarshal(raw, &same)
		want := [][]any{}
		for _, isClass := range []bool{false, true} {
			for _, unit := range one.Said {
				if unit[3] == isClass {
					want = append(want, unit)
				}
			}
		}
		if !reflect.DeepEqual(same, want) {
			t.Errorf("%.100q: %v instead of %v", one.Text, same, want)
		}
	}
}

// A file with very many markers may not keep the service busy.
func TestHostileMarkers(t *testing.T) {
	var before, after, code strings.Builder
	for n := range 20_000 {
		fmt.Fprintf(&before, "// @relation(A-1, A-%d, B-%d, scope=line)\n", n, n%7)
		fmt.Fprintf(&after, "// @relation(A-1, A-%d, C-%d, scope=line)\n", n, n%5)
	}
	for n := range 9_000 {
		fmt.Fprintf(&code, "# @relation(A-%d, scope=line)\ndef f(): pass\n", n)
	}
	document := "[A]\nUID: A-1\n"
	texts := []string{before.String(), after.String(), code.String()}
	folder, names := recipe.Build(t, []recipe.Commit{
		{Files: []recipe.File{{Path: "a.sdoc", Data: &document}, {Path: "a.c", Data: &texts[0]}}},
		{Files: []recipe.File{{Path: "a.c", Data: &texts[1]}, {Path: "a.py", Data: &texts[2]}}, Parents: []int{0}},
	})
	base, start := 0, time.Now()
	s := cases.Open(t, folder, names, cases.View{Base: &base, Head: 1})
	checked, err := requirements.Check(s, nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	problems, lines, err := Check(s, checked.Trees.After, checked.Trees.Before, cases.Settings{Limits: []int{1, 5, 40, 5, 80}}.ScopeLimits())
	if took := time.Since(start); err != nil || len(problems) == 0 || len(lines) > requirements.MaxShown+2 || took > 60*time.Second {
		t.Error(err, len(problems), len(lines), took)
	}
}

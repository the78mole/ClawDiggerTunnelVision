package vulnerabilities

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/analysers"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/recipe"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/texts"
)

func latin(text string) string {
	var out strings.Builder
	for _, one := range []byte(text) {
		out.WriteRune(rune(one))
	}
	return out.String()
}

type call struct {
	Number int
	Files  map[string]string
	Rows   [][]any
	Error  string
}

// The last version in Python wrote down the cases in testdata. They are fixed examples now and must not change.
//
// @relation(REV-078, REV-079, scope=function)
func TestAsRecorded(t *testing.T) {
	cases := recipe.Cases[[]struct {
		Recipe []struct {
			Files []struct {
				recipe.File
				Times int
			}
			Parents []int
		}
		Names, Texts []string
		View         struct {
			Base, Since *int
			Head        int
			Ignore      []string
		}
		Day      string
		Calls    []call
		Results  json.RawMessage
		Concerns bool
	}](t, "testdata/reviews.json")
	var commits []recipe.Commit
	for _, one := range cases[0].Recipe {
		made := recipe.Commit{Parents: one.Parents}
		for _, file := range one.Files {
			if file.Times > 0 {
				data := strings.Repeat(*file.Data, file.Times)
				file.Data = &data
			}
			made.Files = append(made.Files, file.File)
		}
		commits = append(commits, made)
	}
	folder, names := recipe.Build(t, commits)
	if !slices.Equal(names, cases[0].Names) {
		t.Fatal("other commits than in the cases")
	}
	if all := []string{Known, Unsound, Fixed, NotFixed, OnlyOn, OtherNames}; !slices.Equal(all, cases[0].Texts) {
		t.Error(all)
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
		found, err := Finder{refresh(one.Day), answers(t, &one.Calls)}.Find(t.Context(), s)
		if err != nil || len(one.Calls) > 0 {
			t.Fatal(i, err, one.Calls)
		}
		if concerns, err := Concerns(s); err != nil || concerns != one.Concerns {
			t.Error(i, concerns, err)
		}
		var got, want any
		raw, _ := json.Marshal(shown(found))
		_, _ = json.Unmarshal(raw, &got), json.Unmarshal(one.Results, &want)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%d: %s\ninstead of\n%s", i, raw, one.Results)
		}
	}
}

func refresh(day string) func(context.Context, string) (string, error) {
	return func(_ context.Context, name string) (string, error) {
		if name != "rustsec" {
			return "", errors.New("another list")
		}
		if day == "error" {
			return "", &analysers.OutputError{Text: "no answer"}
		}
		return day, nil
	}
}

// answers of the case, if the questions are the same.
func answers(t *testing.T, calls *[]call) analysers.CheckFunc {
	t.Helper()
	return func(_ context.Context, number int, files map[string][]byte) ([]analysers.Row, error) {
		if len(*calls) == 0 {
			t.Fatal("one call more than in the cases")
		}
		next := (*calls)[0]
		*calls = (*calls)[1:]
		given := map[string]string{}
		for path, data := range files {
			given[latin(path)] = latin(string(data))
		}
		if number != next.Number || !maps.Equal(given, next.Files) {
			t.Errorf("%d %v instead of %d %v", number, given, next.Number, next.Files)
		}
		var found []analysers.Row
		for _, row := range next.Rows {
			found = append(found, analysers.Row{Path: recipe.Path(row[0].(string)), Line: int(row[1].(float64)), Rule: row[2].(string), Text: row[3].(string)})
		}
		switch next.Error {
		case "":
			return found, nil
		case "missing":
			return nil, analysers.ErrNotInstalled
		}
		return nil, &analysers.OutputError{Text: next.Error}
	}
}

func shown(found []Result) []any {
	out := []any{}
	for _, one := range found {
		hits, unread := [][]any{}, []string{}
		for _, hit := range one.Hits {
			hits = append(hits, []any{latin(hit.Path), hit.Line, hit.ID, hit.Package, hit.Version, hit.Title, hit.Fixed, hit.Systems, hit.Aliases, hit.Unsound})
		}
		for path := range one.Unread {
			unread = append(unread, latin(path))
		}
		slices.Sort(unread)
		out = append(out, map[string]any{"report": []any{one.Report.Tool, one.Report.Files, latin(one.Report.State)}, "complete": one.Complete, "unread": unread, "hits": hits})
	}
	return out
}

func TestUnusableAnswers(t *testing.T) {
	data := "a\n"
	folder, names := recipe.Build(t, []recipe.Commit{{Files: []recipe.File{{Path: "Cargo.lock", Data: &data}}}})
	s, err := snapshot.Whole(t.Context(), folder, names[0], snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"", "[]", "{}", `{"package": "a", "version": "1", "title": "b", "fixed": null, "systems": [], "aliases": [], "unsound": false}`} {
		found, err := Finder{refresh(""), func(context.Context, int, map[string][]byte) ([]analysers.Row, error) {
			return []analysers.Row{{Path: "Cargo.lock", Line: 1, Rule: "R-1", Text: text}}, nil
		}}.Find(t.Context(), s)
		if err != nil || len(found) != 1 || found[0].Complete || !found[0].Report.Failed() || len(found[0].Hits) > 0 {
			t.Errorf("%s: %+v, %v", text, found, err)
		}
	}
	ended := errors.New("the connection has ended")
	if _, err := (Finder{func(context.Context, string) (string, error) { return "", ended }, nil}).Find(t.Context(), s); !errors.Is(err, ended) {
		t.Error(err)
	}
}

func TestEveryTextHasATranslation(t *testing.T) {
	german := texts.New("German", nil)
	for _, text := range []string{Known, Unsound, Fixed, NotFixed, OnlyOn, OtherNames} {
		if german.Say(text) == text {
			t.Error("no translation:", text)
		}
	}
}

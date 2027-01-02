package snapshot

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/recipe"
)

type view struct {
	Base, Since  *int
	Head         int
	Ignore, Only []string
}

func open(t *testing.T, folder string, names []string, which view) *Snapshot {
	t.Helper()
	options := Options{Ignore: which.Ignore, Only: which.Only}
	if which.Since != nil {
		options.Since = names[*which.Since]
	}
	var s *Snapshot
	var err error
	if which.Base == nil {
		s, err = Whole(t.Context(), folder, names[which.Head], options)
	} else {
		s, err = Open(t.Context(), folder, names[*which.Base], names[which.Head], options)
	}
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// latin is the form in which the cases have bytes, see recipe.
func latin(data []byte) string {
	out := make([]rune, len(data))
	for i, one := range data {
		out[i] = rune(one)
	}
	return string(out)
}

func shown(paths []string) []string {
	out := []string{}
	for _, path := range paths {
		out = append(out, Shown(path))
	}
	return out
}

// The last version in Python wrote down the cases in testdata. They are fixed examples now and must not change.
func TestAsRecorded(t *testing.T) {
	cases := recipe.Cases[struct {
		Recipe []recipe.Commit
		Names  []string
		Views  []struct {
			View view
			Told map[string]any
			Back *struct {
				Touched []string
				Diff    string
			}
		}
		Lines [][]any
	}](t, "testdata/views.json")
	folder, names := recipe.Build(t, cases.Recipe)
	if !reflect.DeepEqual(names, cases.Names) {
		t.Fatal("other commits than in the cases")
	}
	for i, one := range cases.Views {
		s := open(t, folder, names, one.View)
		must := func(found any, err error) any {
			if err != nil {
				t.Errorf("%d: %v", i, err)
			}
			return found
		}
		said := func(found string, err error) any {
			var problem *Error
			if errors.As(err, &problem) {
				return "error"
			}
			return must(found, err)
		}
		const end = math.MaxInt
		of := func(paths []string, err error) any { return shown(must(paths, err).([]string)) }
		tree, all := [][]any{}, must(s.Tree()).(map[string]Entry)
		for _, name := range must(s.Names()).([]string) {
			tree = append(tree, []any{Shown(name), all[name].Mode, all[name].Size})
		}
		counts := [][]any{}
		for _, count := range must(s.LineCounts()).([]Count) {
			counts = append(counts, []any{Shown(count.Path), count.Lines})
		}
		lines, renamed, contents := map[string][]int{}, map[string]string{}, map[string]string{}
		for path, numbers := range must(s.ChangedLines()).(map[string]map[int]bool) {
			sorted := []int{}
			for number := range numbers {
				sorted = append(sorted, number)
			}
			slices.Sort(sorted)
			lines[Shown(path)] = sorted
		}
		for now, before := range must(s.RenamedFiles()).(map[string]string) {
			renamed[Shown(now)] = Shown(before)
		}
		for path, data := range must(s.Contents(must(s.Names()).([]string))).(map[string][]byte) {
			contents[Shown(path)] = latin(data)
		}
		earlier := func(read func(string) ([]byte, bool, error), paths ...string) (found []any) {
			for _, path := range paths {
				data, exists, err := read(path)
				if must(nil, err); exists {
					found = append(found, latin(data))
				} else {
					found = append(found, nil)
				}
			}
			return found
		}
		hits := [][]any{}
		for _, hit := range must(s.Word("a")).([]Hit) {
			hits = append(hits, []any{Shown(hit.Path), hit.Line, hit.Text})
		}
		removed := must(s.RemovedLines()).([]string)
		got := map[string]any{
			"tree": tree, "touched": of(s.TouchedFiles()), "changed": of(s.ChangedFiles()), "counts": counts, "all": of(s.AllFiles()), "moved": of(s.MovedFiles()),
			"unread": of(s.UnreadFiles([]string{"sub/x.lock", "a.py"})), "renamed": renamed, "lines": lines, "removed": append([]string{}, removed...),
			"diff": must(s.Diff(5)), "diff0": must(s.Diff(0)), "word": hits, "contents": contents,
			"touches": []any{must(s.Touches([]string{"**/*.py"})), must(s.Touches([]string{"*.txt", "nothing"})), must(s.Touches([]string{"sub/**"})), must(s.Touches([]string{"nothing"}))},
			"read": []any{said(s.Read("a.py", 1, end)), said(s.Read("many.txt", 1, end)), said(s.Read("many.txt", 440, 9999)), said(s.Read("many.txt", -4, 2)),
				said(s.Read("many.txt", 9000, end)), said(s.Read("bin.dat", 1, end)), said(s.Read("new.py", 1, end)), said(s.Read("gone.py", 1, end)), said(s.Read("link", 1, end)),
				said(s.Read("empty.py", 1, end)), said(s.Read("a.py", 2, 0))},
			"search": []any{said(s.Search("^line [0-9]+$", "")), said(s.Search("a = [0-9]", "")), said(s.Search("a = [0-9]", "a.py")), said(s.Search("nothing at all", "")),
				said(s.Search("(", "")), said(s.Search("z", "new.py")), said(s.Search("-x", ""))},
			"list": []any{must(s.List("")), must(s.List("sub")), must(s.List("/sub/")), must(s.List("su"))},
			"base": earlier(s.BaseContent, "a.py", "old.py", "link", "gone.py", "new.py"), "start": earlier(s.StartContent, "a.py", "both.txt", "new.py"),
			"beginning": latin(must(s.Beginning("run.sh", 5)).([]byte)),
		}
		var same map[string]any
		raw, _ := json.Marshal(got)
		_ = json.Unmarshal(raw, &same)
		for name, want := range one.Told {
			if !reflect.DeepEqual(same[name], want) {
				t.Errorf("%d %s:\n%.1500v\ninstead of\n%.1500v", i, name, same[name], want)
			}
		}
		if one.Back != nil {
			back := must(s.Reversed()).(*Snapshot)
			if touched, diff := of(back.TouchedFiles()), must(back.Diff(5)); !reflect.DeepEqual(touched, one.Back.Touched) || diff != one.Back.Diff {
				t.Errorf("%d backwards: %v\n%v", i, touched, diff)
			}
		}
	}
	for _, one := range cases.Lines {
		want := []string{}
		for _, line := range one[1].([]any) {
			want = append(want, line.(string))
		}
		if got := SplitLines([]byte(recipe.Path(one[0].(string)))); !slices.Equal(got, want) {
			t.Errorf("%q: %q instead of %q", one[0], got, want)
		}
	}
}

func TestWhatIsNoCommit(t *testing.T) {
	data := "x\n"
	folder, names := recipe.Build(t, []recipe.Commit{{Files: []recipe.File{{Path: "a", Data: &data}}}})
	for _, name := range []string{"", "-x", "gone", names[0] + ":a"} {
		if _, err := Whole(t.Context(), folder, name, Options{}); err == nil {
			t.Errorf("%q is a commit", name)
		}
	}
	ctx, stop := context.WithCancel(t.Context())
	s, err := Whole(ctx, folder, names[0], Options{})
	if err != nil {
		t.Fatal(err)
	}
	stop()
	if _, err := s.Tree(); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}

// A change that deletes a lot must still fit into a request. What is left out counts as not read, see OmittedFiles.
//
// @relation(REV-129, scope=function)
func TestDeletedFilesInAVeryLargeChange(t *testing.T) {
	line, small, changed := "a line that is gone\n", "small and gone\n", "b\n"
	folder, names := recipe.Build(t, []recipe.Commit{
		{Files: []recipe.File{{Path: "large.py", Data: &line, Times: 100_000}, {Path: "small.py", Data: &small}, {Path: "a.py", Data: &line}}},
		{Files: []recipe.File{{Path: "large.py"}, {Path: "small.py"}, {Path: "a.py", Data: &changed}}, Parents: []int{0}},
		{Files: []recipe.File{{Path: "small.py"}, {Path: "a.py", Data: &changed}}, Parents: []int{0}},
	})
	for head, omitted := range map[int][]string{1: {"large.py", "small.py"}, 2: nil} {
		s, err := Open(t.Context(), folder, names[0], names[head], Options{})
		if err != nil {
			t.Fatal(err)
		}
		diff, err := s.Diff(5)
		if err != nil || len(diff) > 2000 || !strings.Contains(diff, "+b") || !strings.Contains(diff, "deleted file mode") || strings.Contains(diff, "-small and gone") != (head == 2) {
			t.Errorf("%d: %d bytes, %v\n%.500s", head, len(diff), err, diff)
		}
		if found, err := s.OmittedFiles(5); err != nil || !reflect.DeepEqual(found, omitted) {
			t.Error(head, found, err)
		}
	}
}

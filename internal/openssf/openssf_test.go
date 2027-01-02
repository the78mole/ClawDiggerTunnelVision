package openssf

import (
	"fmt"
	"regexp"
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
// @relation(REV-134, REV-135, scope=function)
func TestAsRecorded(t *testing.T) {
	for _, one := range recipe.Cases[[]struct {
		Kind, Text, Said, Fits string
		Alone                  bool
		Recipe                 []recipe.Commit
		Views                  []struct {
			View cases.View
			Said string
		}
	}](t, "testdata/criteria.json") {
		switch one.Kind {
		case "repository":
			folder, names := recipe.Build(t, one.Recipe)
			for i, which := range one.Views {
				cases.Same(t, fmt.Sprint("view ", i), told(t, cases.Open(t, folder, names, which.View)), which.Said)
			}
		case "workflow":
			text, alone := commands([]byte(recipe.Path(one.Text)))
			cases.Same(t, fmt.Sprintf("%.300q", one.Text), []string{text}, one.Said)
			if got := fitting(text); got != one.Fits || alone != one.Alone {
				t.Errorf("%.300q: %q %v instead of %q %v", one.Text, got, alone, one.Fits, one.Alone)
			}
		case "path":
			if got := kinds(one.Text); got != one.Said {
				t.Errorf("%q is %q instead of %q", one.Text, got, one.Said)
			}
		}
	}
}

func told(t *testing.T, s *snapshot.Snapshot) (lines []string) {
	t.Helper()
	if s.IsWhole() {
		rows, err := Criteria(s)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			lines = append(lines, snapshot.Shown(fmt.Sprintf("%s %s %s %s", row.Name, row.State, row.Note, strings.Join(row.Files, "|"))))
		}
		return lines
	}
	problems, err := Worsened(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, found := range problems {
		lines = append(lines, fmt.Sprintf("%s %s %s %s", found.Rule, snapshot.Shown(found.Path), found.Severity, found.Text))
	}
	return lines
}

func words(names []string, fits []bool) string {
	var found []string
	for i, name := range names {
		if fits[i] {
			found = append(found, name)
		}
	}
	return strings.Join(found, " ")
}

func fitting(text string) string {
	return words([]string{"sast", "signing", "releases", "wrapper"}, []bool{sast.MatchString(text), isSigned(text), release.MatchString(text), wrapper.MatchString(text)})
}

func kinds(path string) string {
	fits := []bool{policy.MatchString(path), isLicense(path)}
	for _, one := range []*regexp.Regexp{contributing, updates, workflow, otherCI} {
		fits = append(fits, one.MatchString(path))
	}
	return words([]string{"policy", "license", "contributing", "updates", "workflow", "other"}, fits)
}

func TestEveryTextIsKnown(t *testing.T) {
	all := []string{program}
	for _, one := range lost {
		all = append(all, one.text)
	}
	for _, list := range []map[string]string{Names, States, Notes} {
		for _, text := range list {
			all = append(all, text)
		}
	}
	// A model only translates what the list has. So with all of these as known texts, the same ones are missing as without.
	missing := len(texts.New("French", nil).Missing("French"))
	known := map[string]string{}
	for _, text := range all {
		known[text] = "x"
	}
	if left := len(texts.New("French", known).Missing("French")); missing-left != len(known) {
		t.Errorf("%d of %d texts are in the list", missing-left, len(known))
	}
}

func TestFirstFiles(t *testing.T) {
	if shown, others := FirstFiles(make([]string, 12)); len(shown) != 10 || others != 2 {
		t.Error(len(shown), others)
	}
	if shown, others := FirstFiles(nil); len(shown) != 0 || others != 0 {
		t.Error(len(shown), others)
	}
}

// Workflows of a stranger may not keep the service busy.
func TestHostileWorkflows(t *testing.T) {
	start := time.Now()
	for _, part := range []string{"gpg ", "gpg -a", "--provenance=false ", "--provenance= ", "pypa/gh-action-pypi-publish ", "minisign - ", "sonar", "&a [*a, ", "[", "{a: ", "- ", "? ", "!a "} {
		text := strings.Repeat(part, maxWorkflow/4/len(part))
		isSigned(text)
		_, _, _ = sast.MatchString(text), release.MatchString(text), wrapper.MatchString(text)
		commands([]byte(text))
		commands([]byte("on: push\njobs: " + text))
	}
	if took := time.Since(start); took > 60*time.Second {
		t.Error(took)
	}
}

func FuzzCommands(f *testing.F) {
	f.Add([]byte("on: [push]\njobs:\n  a:\n    steps:\n      - &s\n        run: cosign sign x\n      - *s\n"))
	f.Fuzz(func(_ *testing.T, data []byte) {
		text, _ := commands(data)
		isSigned(text)
	})
}

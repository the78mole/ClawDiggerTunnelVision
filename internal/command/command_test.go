package command

// @relation(REV-009, scope=file)

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

// The last version in Python wrote down the cases in testdata. They are fixed examples now and must not change.
func TestReadsAsRecorded(t *testing.T) {
	data, err := os.ReadFile("testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Text    string
		Command *Command
	}
	if err := json.Unmarshal(data, &cases); err != nil || len(cases) < 600 {
		t.Fatal(len(cases), err)
	}
	for _, one := range cases {
		if got := Parse(one.Text, "digger"); !reflect.DeepEqual(got, one.Command) {
			t.Errorf("%q: %v instead of %v", one.Text, got, one.Command)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add("> a\n@digger review deep force")
	f.Fuzz(func(t *testing.T, text string) {
		found := Parse(text, "digger")
		if found == nil {
			return
		}
		if !strings.Contains(strings.ToLower(text), "@digger") {
			t.Error("a command for nobody")
		}
		if again := Parse("@digger "+found.String(), "digger"); !reflect.DeepEqual(again, found) {
			t.Errorf("%v is read as %v", found, again)
		}
	})
}

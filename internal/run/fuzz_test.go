package run

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	fuzzTest = regexp.MustCompile(`(?m)^func (Fuzz\w+)\(`)
	inMatrix = regexp.MustCompile(`\{package: (\S+), target: (\S+)\}`)
)

// A test with random input that the workflow does not name would only ever run with its first inputs.
//
// @relation(DEL-007, scope=function)
func TestEveryFuzzTestRuns(t *testing.T) {
	workflow, err := os.ReadFile("../../.github/workflows/fuzz.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wanted, found []string
	for _, one := range inMatrix.FindAllStringSubmatch(string(workflow), -1) {
		found = append(found, one[1]+" "+one[2])
	}
	err = filepath.WalkDir("..", func(path string, _ fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(path, "_test.go") {
			return err
		}
		text, err := os.ReadFile(path)
		for _, one := range fuzzTest.FindAllStringSubmatch(string(text), -1) {
			wanted = append(wanted, filepath.ToSlash(strings.TrimPrefix(filepath.Dir(path), ".."+string(filepath.Separator)))+" "+one[1])
		}
		return err
	})
	slices.Sort(wanted)
	slices.Sort(found)
	if err != nil || len(wanted) == 0 || !slices.Equal(wanted, found) {
		t.Errorf("in the code: %q\nin the workflow: %q\n%v", wanted, found, err)
	}
}

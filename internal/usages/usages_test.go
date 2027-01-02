package usages

import (
	"strings"
	"testing"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/recipe"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/recipe/cases"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

// The last version in Python wrote down the cases in testdata. They are fixed examples now and must not change.
func TestRepositories(t *testing.T) {
	cases.Each(t, "../requirements/testdata/repositories.json", func(t *testing.T, s *snapshot.Snapshot, _ cases.Settings, told cases.Told) {
		if told.Error {
			return
		}
		found, err := Find(s)
		if err != nil {
			t.Fatal(err)
		}
		cases.Same(t, "usages", Text(found), told.Usages)
	})
}

func TestLines(t *testing.T) {
	for _, one := range recipe.Cases[[][2]string](t, "testdata/lines.json") {
		if got := defined(one[0]); got != one[1] {
			t.Errorf("%q defines %q instead of %q", one[0], got, one[1])
		}
	}
}

// Every line looks for the function around it. In a large file without any, this may not take long.
func TestHostileFile(t *testing.T) {
	lines := strings.Split(strings.Repeat(" a\n\n  b\n", 300_000), "\n")
	numbers := make([]int, 0, len(lines))
	for i := range lines {
		numbers = append(numbers, i+1)
	}
	start := time.Now()
	if found := touched(lines, numbers); len(found) != 0 || time.Since(start) > 60*time.Second {
		t.Error(len(found), time.Since(start))
	}
}

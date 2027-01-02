package main

import (
	"os"
	"strings"
	"testing"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/analysers"
)

func TestMain(m *testing.M) {
	if code, known := analysers.Tool(os.Args[1:], os.Stdout, os.Stderr); known {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

func TestEveryAnalyserHasASample(t *testing.T) {
	for _, one := range analysers.All {
		if sampleFor(one) == "" {
			t.Error(one.Name)
		}
	}
}

func TestOneJob(t *testing.T) {
	var out strings.Builder
	if err := answer(t.Context(), strings.NewReader(`{"number": 12, "files": {"a.json": "Ww=="}}`), &out, ""); err != nil ||
		out.String() != `{"rows": [["a.json", 1, "syntax", "Expecting value"]]}` {
		t.Error(err, out.String())
	}
}

func TestWhatIsNotInstalled(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	var out strings.Builder
	err := test(t.Context(), &out, "")
	if err == nil || err.Error() != "14 analysers do not work" {
		t.Error(err)
	}
	for _, line := range []string{"ruff (a.py): not installed\n", "syntax (a.json): works\n", "RustSec (Cargo.lock): works\n", "emulation (.github/workflows/a.yml): works\n"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("%q is missing in\n%s", line, &out)
		}
	}
}

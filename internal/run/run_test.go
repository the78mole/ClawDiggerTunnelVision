package run

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestNoTextLooksLikeAnEntryOfItsOwn(t *testing.T) {
	for _, evil := range []string{"x\nlevel=ERROR msg=fake", "x\r\nlevel=ERROR", "x\u2028y", "x\x1b[2Jy", `x" level=ERROR msg="fake`} {
		var out bytes.Buffer
		newLog(&out).Info("token refused", "repository", evil, "error", errors.New(evil))
		text := strings.TrimSuffix(out.String(), "\n")
		if strings.ContainsAny(text, "\n\r\x1b\u2028") || strings.Contains(text, `x" `) {
			t.Errorf("%q", text)
		}
	}
}

func TestBugBecomesAnError(t *testing.T) {
	if err := Safely("x", func() error { panic("secret") }, "job", 5); err == nil || err.Error() != "a bug in the x, the log of the service says where" {
		t.Error(err)
	}
	if err := Safely("x", func() error { return os.ErrNotExist }); !errors.Is(err, os.ErrNotExist) {
		t.Error(err)
	}
	if err := Safely("x", func() error { return nil }); err != nil {
		t.Error(err)
	}
}

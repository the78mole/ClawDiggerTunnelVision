package toml

import (
	"errors"
	"strings"
	"testing"
)

func FuzzRead(f *testing.F) {
	for _, text := range []string{"[[package]]\nname = \"a\"\nversion = '1' # c\n", "a = {b.c = [1, 2.5e3, 2021-01-02T03:04:05Z], d = \"\"\"\n\\u00e4\\\n \"\"\"}\n[a.b]\n", "a.\"b c\" = true\r\n"} {
		f.Add(text)
	}
	f.Fuzz(func(t *testing.T, text string) {
		found, err := Read(text)
		if (found == nil) == (err == nil) {
			t.Error(found, err)
		}
		var wrong *Error
		if err != nil && (!errors.As(err, &wrong) || wrong.Line < 1 || wrong.Line > strings.Count(text, "\n")+1) {
			t.Error(err)
		}
	})
}

package repository

import (
	"strings"
	"testing"
)

func TestValid(t *testing.T) {
	for _, name := range []string{"a/b", "A-1/b.c_d-e", "a/.github", "a/...", strings.Repeat("a", 100) + "/b"} {
		if !Valid(name) {
			t.Errorf("%q is refused", name)
		}
	}
	for _, name := range []string{"", "a", "a/", "/b", "a/b/c", "a/.", "a/..", "../b", "a/b\n", "a/b?c", "a/%2e", "a/ü",
		strings.Repeat("a", 101) + "/b"} {
		if Valid(name) {
			t.Errorf("%q is accepted", name)
		}
	}
}

func TestFileName(t *testing.T) {
	if got := FileName("A/b.C"); got != "a%2Fb.c" {
		t.Error(got)
	}
}

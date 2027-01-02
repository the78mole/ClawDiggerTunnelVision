package characters

import (
	"regexp"
	"testing"
)

func TestWords(t *testing.T) {
	word, space := regexp.MustCompile(`\A`+Word+`\z`), regexp.MustCompile(`\A`+Space+`\z`)
	for r := rune(0); r < 0x30000; r++ {
		if r >= 0xD800 && r < 0xE000 {
			continue
		}
		if word.MatchString(string(r)) != IsWord(r) || space.MatchString(string(r)) != IsSpace(r) {
			t.Errorf("%U", r)
		}
	}
	for _, r := range "a_9ä٣²中" {
		if !IsWord(r) {
			t.Errorf("%q is part of a word", r)
		}
	}
	for _, r := range " \t\n\v\f\r\x1c\x1f\u0085\u00a0\u2028\u3000" {
		if !IsSpace(r) {
			t.Errorf("%q is a space", r)
		}
	}
	if IsSpace('\u200b') || IsSpace('\u180e') || IsWord('\u0301') || IsWord('-') {
		t.Error("neither a space nor a word")
	}
}

func TestFold(t *testing.T) {
	for _, one := range [][2]string{{"GROSS", "Groß"}, {"gross", "GROẞ"}, {"ſteht", "STEHT"}, {"ﬁnal", "FINAL"}, {"Σ", "ς"}, {"K", "k"}, {"İ", "i\u0307"}} {
		if Fold(one[0]) != Fold(one[1]) {
			t.Errorf("%q is not %q", one[0], one[1])
		}
	}
	if Fold("ı") == Fold("i") || Fold("a") == Fold("b") {
		t.Error("other letters are the same")
	}
}

func TestTexts(t *testing.T) {
	for _, one := range [][2]string{
		{Strip("\u00a0 a b\x1c"), "a b"}, {StripLeft(" a "), "a "}, {StripRight(" a "), " a"}, {First("äöü", 2), "äö"}, {First("äöü", 9), "äöü"}, {First("abc", 0), ""},
		{Lower("LİC"), "li\u0307c"}, {Lower("K"), "k"},
	} {
		if one[0] != one[1] {
			t.Errorf("%q instead of %q", one[0], one[1])
		}
	}
}

package analysers

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
)

// Classes for regular expressions that cover all scripts. The short forms of Go such as \w only know ASCII.
const (
	word    = characters.Word
	notWord = `[^` + characters.WordClass + `]`
	space   = characters.Space
	noSpace = `[^` + characters.SpaceClass + `]`
)

// endOfLine is the length of the line break at the start of a text, or 0. Programs disagree about what ends a line, so
// everything counts that one of them can mean.
func endOfLine(text string) int {
	r, size := utf8.DecodeRuneInString(text)
	switch {
	case strings.HasPrefix(text, "\r\n"):
		return 2
	case r >= '\n' && r <= '\r', r >= 0x1c && r <= 0x1e, r == 0x85, r == 0x2028, r == 0x2029:
		return size
	}
	return 0
}

func splitLines(text string) []string {
	var lines []string
	start := 0
	for at := 0; at < len(text); {
		if size := endOfLine(text[at:]); size > 0 {
			lines = append(lines, text[start:at])
			at += size
			start = at
			continue
		}
		_, size := utf8.DecodeRuneInString(text[at:])
		at += size
	}
	if start < len(text) {
		lines = append(lines, text[start:])
	}
	return lines
}

// oneBreak makes every line break of the output of a program the same.
var oneBreak = strings.NewReplacer("\r\n", "\n", "\r", "\n")

// ComparePaths sorts names as the other parts of the service do: by characters. A byte that is no text comes before the
// rare characters from U+E000 on.
func ComparePaths(a, b string) int {
	if utf8.ValidString(a) && utf8.ValidString(b) {
		return strings.Compare(a, b)
	}
	for a != "" && b != "" {
		first, sizeA := character(a)
		second, sizeB := character(b)
		if first != second {
			return int(first - second)
		}
		a, b = a[sizeA:], b[sizeB:]
	}
	return len(a) - len(b)
}

// noText is what JSON has in place of a byte that is no text: \udc80 to \udcff.
const noText = 0xDC00

func character(text string) (rune, int) {
	r, size := utf8.DecodeRuneInString(text)
	if r == utf8.RuneError && size == 1 {
		return noText + rune(text[0]), 1
	}
	return r, size
}

// quote writes a text for JSON, only with ASCII. So it has no line breaks, and keeps names of files that are no text.
func quote(text string) string {
	var out strings.Builder
	out.Grow(len(text) + 2)
	out.WriteByte('"')
	for text != "" {
		r, size := character(text)
		text = text[size:]
		switch short := strings.IndexRune("\"\\\b\f\n\r\t", r); {
		case short >= 0:
			out.WriteByte('\\')
			out.WriteByte(`"\bfnrt`[short])
		case r >= 0x20 && r < 0x7F:
			out.WriteByte(byte(r))
		case r > 0xFFFF:
			fmt.Fprintf(&out, `\u%04x\u%04x`, 0xD800+(r-0x10000)>>10, 0xDC00+(r-0x10000)&0x3FF)
		default:
			fmt.Fprintf(&out, `\u%04x`, r)
		}
	}
	out.WriteByte('"')
	return out.String()
}

func quoteAll(texts []string) string {
	quoted := make([]string, len(texts))
	for i, text := range texts {
		quoted[i] = quote(text)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

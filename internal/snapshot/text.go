package snapshot

import (
	"bytes"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Decode text. Every sequence of bytes that is no UTF-8 becomes one replacement character, as the Unicode standard recommends
// it (version 16, section 3.9, "maximal subparts").
func Decode(data []byte) string {
	if utf8.Valid(data) {
		return string(data)
	}
	var out strings.Builder
	for len(data) > 0 {
		found, size := utf8.DecodeRune(data)
		if found == utf8.RuneError && size == 1 {
			size = broken(data)
		}
		out.WriteRune(found)
		data = data[size:]
	}
	return out.String()
}

// broken is the length of the longest beginning of a character at the start of data, which is not complete.
func broken(data []byte) int {
	first, more, low, high := data[0], 0, byte(0x80), byte(0xBF)
	switch {
	case first >= 0xC2 && first <= 0xDF:
		more = 1
	case first >= 0xE0 && first <= 0xEF:
		more = 2
		if first == 0xE0 {
			low = 0xA0
		} else if first == 0xED {
			high = 0x9F
		}
	case first >= 0xF0 && first <= 0xF4:
		more = 3
		if first == 0xF0 {
			low = 0x90
		} else if first == 0xF4 {
			high = 0x8F
		}
	}
	size := 1
	for size <= more && size < len(data) && data[size] >= low && data[size] <= high {
		size++
		low, high = 0x80, 0xBF
	}
	return size
}

// SplitLines as git counts them. Other characters that can end a line, such as U+2028, stay inside.
func SplitLines(data []byte) []string {
	lines := strings.Split(Decode(data), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	for i, line := range lines {
		lines[i] = strings.TrimSuffix(line, "\r")
	}
	return lines
}

// IsBinary says whether git would take this for no text.
func IsBinary(data []byte) bool { return bytes.IndexByte(data[:min(len(data), binaryIn)], 0) >= 0 }

// Shown is a name that every program can read. git also allows names that are no text.
func Shown(path string) string {
	if utf8.ValidString(path) {
		return path
	}
	var out strings.Builder
	for len(path) > 0 {
		found, size := utf8.DecodeRuneInString(path)
		if found == utf8.RuneError && size == 1 {
			fmt.Fprintf(&out, `\x%02x`, path[0])
		} else {
			out.WriteString(path[:size])
		}
		path = path[size:]
	}
	return out.String()
}

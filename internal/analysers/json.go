package analysers

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// A reader of JSON of our own, for two reasons: it names the place and the reason of an error as the other parts of the
// service do, which encoding/json does not, and it keeps names of files that are no text.

const (
	maxDepth  = 50_000
	maxDigits = 4300 // of a whole number, more can only be an attack
)

// number is kept as it is written.
type number string

func (n number) whole() bool { return !strings.ContainsAny(string(n), ".eEIN") }

// jsonError says what is wrong at a position of the text.
type jsonError struct {
	text string
	what string
	at   int
	// Something that is no error of the file: a limit of ours.
	tooDeep, tooLong bool
}

func (e *jsonError) line() int { return strings.Count(e.text[:e.at], "\n") + 1 }

func (e *jsonError) Error() string {
	if e.tooDeep || e.tooLong {
		return e.what
	}
	column := utf8.RuneCountInString(e.text[strings.LastIndexByte(e.text[:e.at], '\n')+1:e.at]) + 1
	return fmt.Sprintf("%s: line %d column %d (char %d)", e.what, e.line(), column, utf8.RuneCountInString(e.text[:e.at]))
}

type jsonReader struct {
	text  string
	at    int
	depth int
}

// readJSON gives nil, bool, number, string, []any or map[string]any.
func readJSON(text string) (any, *jsonError) {
	r := &jsonReader{text: text}
	r.skip()
	value, err := r.value()
	if err != nil {
		return nil, err
	}
	if r.skip(); r.at != len(text) {
		return nil, r.wrong("Extra data", r.at)
	}
	return value, nil
}

func (r *jsonReader) wrong(what string, at int) *jsonError {
	return &jsonError{text: r.text, what: what, at: at}
}

func (r *jsonReader) skip() {
	for r.at < len(r.text) && strings.IndexByte(" \t\n\r", r.text[r.at]) >= 0 {
		r.at++
	}
}

func (r *jsonReader) next(one byte) bool { return r.at < len(r.text) && r.text[r.at] == one }

var words = []struct {
	text  string
	value any
}{{"null", nil}, {"true", true}, {"false", false}, {"NaN", number("NaN")}, {"Infinity", number("Infinity")}, {"-Infinity", number("-Infinity")}}

func (r *jsonReader) value() (any, *jsonError) {
	switch {
	case r.next('"'):
		return r.string()
	case r.next('{'), r.next('['):
		if r.depth++; r.depth > maxDepth {
			return nil, &jsonError{what: "nested too deeply", tooDeep: true}
		}
		defer func() { r.depth-- }()
		if r.next('{') {
			return r.object()
		}
		return r.array()
	}
	for _, one := range words {
		if strings.HasPrefix(r.text[r.at:], one.text) {
			r.at += len(one.text)
			return one.value, nil
		}
	}
	return r.number()
}

func (r *jsonReader) digits() int {
	start := r.at
	for r.at < len(r.text) && r.text[r.at] >= '0' && r.text[r.at] <= '9' {
		r.at++
	}
	return r.at - start
}

func (r *jsonReader) number() (any, *jsonError) {
	start := r.at
	if r.next('-') {
		r.at++
	}
	count := 1
	if r.next('0') {
		r.at++
	} else if count = r.digits(); count == 0 {
		return nil, r.wrong("Expecting value", start)
	}
	whole := r.at
	if r.next('.') {
		if r.at++; r.digits() == 0 {
			r.at = whole
		}
	}
	before := r.at
	if r.next('e') || r.next('E') {
		if r.at++; r.next('+') || r.next('-') {
			r.at++
		}
		if r.digits() == 0 {
			r.at = before
		}
	}
	if r.at == whole && count > maxDigits {
		return nil, &jsonError{what: fmt.Sprintf("Exceeds the limit (%d digits) for integer string conversion: value has %d digits; "+
			"use sys.set_int_max_str_digits() to increase the limit", maxDigits, count), tooLong: true}
	}
	return number(r.text[start:r.at]), nil
}

func (r *jsonReader) array() (any, *jsonError) {
	r.at++
	found := []any{}
	if r.skip(); r.next(']') {
		r.at++
		return found, nil
	}
	for {
		value, err := r.value()
		if err != nil {
			return nil, err
		}
		found = append(found, value)
		if done, err := r.more(']', "array"); done || err != nil {
			return found, err
		}
	}
}

func (r *jsonReader) object() (any, *jsonError) {
	r.at++
	found := map[string]any{}
	if r.skip(); r.next('}') {
		r.at++
		return found, nil
	}
	for {
		if !r.next('"') {
			return nil, r.wrong("Expecting property name enclosed in double quotes", r.at)
		}
		name, err := r.string()
		if err != nil {
			return nil, err
		}
		if r.skip(); !r.next(':') {
			return nil, r.wrong("Expecting ':' delimiter", r.at)
		}
		r.at++
		r.skip()
		value, err := r.value()
		if err != nil {
			return nil, err
		}
		found[name] = value
		if done, err := r.more('}', "object"); done || err != nil {
			return found, err
		}
	}
}

// more goes on to the next element, or behind the end.
func (r *jsonReader) more(end byte, what string) (done bool, err *jsonError) {
	if r.skip(); r.next(end) {
		r.at++
		return true, nil
	}
	if !r.next(',') {
		return false, r.wrong("Expecting ',' delimiter", r.at)
	}
	comma := r.at
	r.at++
	if r.skip(); r.next(end) {
		return false, r.wrong("Illegal trailing comma before end of "+what, comma)
	}
	return false, nil
}

func (r *jsonReader) string() (string, *jsonError) {
	begin := r.at
	r.at++
	start := r.at
	var out []byte // only needed after the first escape
	for ; r.at < len(r.text); r.at++ {
		switch one := r.text[r.at]; {
		case one == '"':
			part := r.text[start:r.at]
			r.at++
			if out == nil {
				return part, nil
			}
			return string(append(out, part...)), nil
		case one < 0x20:
			return "", r.wrong("Invalid control character at", r.at)
		case one == '\\':
			out = append(out, r.text[start:r.at]...)
			if r.at+1 == len(r.text) {
				return "", r.wrong("Unterminated string starting at", begin)
			}
			var err *jsonError
			if out, err = r.escape(out); err != nil {
				return "", err
			}
			start = r.at + 1
		}
	}
	return "", r.wrong("Unterminated string starting at", begin)
}

// escape reads from a backslash up to the last character of the escape.
func (r *jsonReader) escape(out []byte) ([]byte, *jsonError) {
	begin := r.at
	r.at++
	if at := strings.IndexByte(`"\/bfnrt`, r.text[r.at]); at >= 0 {
		return append(out, "\"\\/\b\f\n\r\t"[at]), nil
	}
	if r.text[r.at] != 'u' {
		return nil, r.wrong(`Invalid \escape`, begin)
	}
	first, ok := r.hex(r.at + 1)
	if !ok {
		return nil, r.wrong(`Invalid \uXXXX escape`, r.at)
	}
	r.at += 4
	if first >= 0xD800 && first < 0xDC00 && strings.HasPrefix(r.text[r.at+1:], `\u`) && r.at+7 < len(r.text) {
		second, ok := r.hex(r.at + 3)
		if !ok {
			return nil, r.wrong(`Invalid \uXXXX escape`, r.at+2)
		}
		if second >= 0xDC00 && second < 0xE000 {
			r.at += 6
			return utf8.AppendRune(out, 0x10000+(first-0xD800)<<10+second-0xDC00), nil
		}
	}
	if first >= noText+0x80 && first <= noText+0xFF {
		return append(out, byte(first-noText)), nil
	}
	return utf8.AppendRune(out, first), nil
}

// hex reads four digits. Behind them, at least the end of the string has to follow.
func (r *jsonReader) hex(at int) (rune, bool) {
	if at+4 >= len(r.text) {
		return 0, false
	}
	var found rune
	for _, one := range []byte(r.text[at : at+4]) {
		switch {
		case one >= '0' && one <= '9':
			found = found<<4 + rune(one-'0')
		case one|0x20 >= 'a' && one|0x20 <= 'f':
			found = found<<4 + rune(one|0x20-'a') + 10
		default:
			return 0, false
		}
	}
	return found, true
}

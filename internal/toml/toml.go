// Package toml reads TOML 1.0 (https://toml.io/en/v1.0.0): Cargo.lock, the list of RustSec and the configuration of StrictDoc.
// It is strict: whoever gets a result can rely on it that every other program reads the same. Numbers and dates are checked but
// not converted, because nobody here needs them.
package toml

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxNested = 100  // lists and tables inside of each other
	maxDigits = 4300 // of a whole number, as in other programs
)

// Other is a value whose content nobody needs: a number, a date or a time.
type Other string

// Table has strings, bools, Other, []any, *Table and Tables as its values.
type Table struct {
	values  map[string]any
	defined int  // the number of the section that has defined it. 0: it only contains others until now
	closed  bool // nothing can be added, as it is written in braces
}

// Tables are written as [[name]].
type Tables struct{ All []*Table }

// Has says whether there is anything in it.
func (t *Table) Has() bool { return t != nil && len(t.values) > 0 }

// Get a value, or nil.
func (t *Table) Get(name string) any {
	if t == nil {
		return nil
	}
	return t.values[name]
}

type Error struct {
	Line int
	Text string
}

func (e *Error) Error() string { return fmt.Sprintf("%s (line %d)", e.Text, e.Line) }

type reader struct {
	text    string
	at      int
	section int
	nested  int
}

func Read(text string) (*Table, error) {
	r := &reader{text: strings.ReplaceAll(text, "\r\n", "\n"), section: 1}
	root := newTable(0)
	here := root
	for {
		r.blanks()
		if r.at == len(r.text) {
			return root, nil
		}
		var err error
		switch r.text[r.at] {
		case '\n':
			r.at++
			continue
		case '#':
		case '[':
			here, err = r.header(root)
		default:
			err = r.pair(here)
		}
		if err == nil {
			err = r.endOfLine()
		}
		if err != nil {
			return nil, err
		}
	}
}

func newTable(section int) *Table { return &Table{values: map[string]any{}, defined: section} }

func (r *reader) wrong(text string) error {
	return &Error{strings.Count(r.text[:min(r.at, len(r.text))], "\n") + 1, text}
}

func (r *reader) starts(text string) bool { return strings.HasPrefix(r.text[r.at:], text) }

func (r *reader) take(text string) bool {
	if !r.starts(text) {
		return false
	}
	r.at += len(text)
	return true
}

func (r *reader) blanks() {
	for r.at < len(r.text) && (r.text[r.at] == ' ' || r.text[r.at] == '\t') {
		r.at++
	}
}

// forbidden are the control characters, except for the tab.
func forbidden(one byte) bool { return one < 0x20 && one != '\t' || one == 0x7F }

func (r *reader) comment() error {
	if !r.starts("#") {
		return nil
	}
	for ; r.at < len(r.text) && r.text[r.at] != '\n'; r.at++ {
		if forbidden(r.text[r.at]) {
			return r.wrong("a control character")
		}
	}
	return nil
}

func (r *reader) endOfLine() error {
	r.blanks()
	if err := r.comment(); err != nil {
		return err
	}
	if r.at < len(r.text) && !r.take("\n") {
		return r.wrong("something behind the end of a value or a name")
	}
	return nil
}

// Tables ----------------------------------------------------------------------

// header is the start of a section: [name] or [[name]].
func (r *reader) header(root *Table) (*Table, error) {
	end, several := "]", r.starts("[[")
	r.at++
	if several {
		r.at++
		end = "]]"
	}
	r.blanks()
	names, err := r.names()
	if err != nil {
		return nil, err
	}
	if !r.take(end) {
		return nil, r.wrong("the end of the name of a table is missing")
	}
	r.section++
	parent := root
	for _, name := range names[:len(names)-1] {
		if parent = parent.inside(name); parent == nil {
			return nil, r.wrong("the name of a table already has a value")
		}
	}
	last := names[len(names)-1]
	before, exists := parent.values[last]
	made := newTable(r.section)
	if several {
		list, ok := before.(*Tables)
		if exists && !ok {
			return nil, r.wrong("the name of a table already has a value")
		}
		if !exists {
			list = &Tables{}
			parent.values[last] = list
		}
		list.All = append(list.All, made)
		return made, nil
	}
	if !exists {
		parent.values[last] = made
		return made, nil
	}
	table, ok := before.(*Table)
	if !ok || table.closed || table.defined != 0 {
		return nil, r.wrong("a table is defined twice")
	}
	table.defined = r.section
	return table, nil
}

// inside gives the table of this name. It is made if there is none, and nil if the name already has another value.
func (t *Table) inside(name string) *Table {
	switch found := t.values[name].(type) {
	case nil:
		made := newTable(0)
		t.values[name] = made
		return made
	case *Table:
		if !found.closed {
			return found
		}
	case *Tables:
		return found.All[len(found.All)-1]
	}
	return nil
}

// pair is a name with its value.
func (r *reader) pair(to *Table) error {
	names, err := r.names()
	if err != nil {
		return err
	}
	if !r.take("=") {
		return r.wrong("a \"=\" is missing")
	}
	r.blanks()
	value, err := r.value()
	if err != nil {
		return err
	}
	for _, name := range names[:len(names)-1] {
		if _, isList := to.values[name].(*Tables); isList {
			return r.wrong("a list of tables gets a value")
		}
		if to = to.inside(name); to == nil || to.defined != 0 && to.defined != r.section {
			return r.wrong("a table gets a value outside of its section")
		}
		to.defined = r.section
	}
	last := names[len(names)-1]
	if _, exists := to.values[last]; exists {
		return r.wrong("a name has two values")
	}
	to.values[last] = value
	return nil
}

// names with points between them, and the blanks around them.
func (r *reader) names() ([]string, error) {
	var found []string
	for {
		name, err := r.name()
		if err != nil {
			return nil, err
		}
		found = append(found, name)
		r.blanks()
		if !r.take(".") {
			return found, nil
		}
		r.blanks()
	}
}

func (r *reader) name() (string, error) {
	switch {
	case r.starts(`"`):
		return r.basic()
	case r.starts("'"):
		return r.literal()
	}
	from := r.at
	for ; r.at < len(r.text); r.at++ {
		one := r.text[r.at]
		if one|0x20 < 'a' || one|0x20 > 'z' {
			if (one < '0' || one > '9') && one != '_' && one != '-' {
				break
			}
		}
	}
	if r.at == from {
		return "", r.wrong("a name is missing")
	}
	return r.text[from:r.at], nil
}

// Values ----------------------------------------------------------------------

var (
	tomlNumber = regexp.MustCompile(`^(?:0x[0-9A-Fa-f](?:_?[0-9A-Fa-f])*|0b[01](?:_?[01])*|0o[0-7](?:_?[0-7])*|[+-]?(?:inf|nan)|` +
		`[+-]?(?:0|[1-9](?:_?[0-9])*)(?:\.[0-9](?:_?[0-9])*)?(?:[eE][+-]?[0-9](?:_?[0-9])*)?)`)
	tomlTime = regexp.MustCompile(`^(?:(\d{4}-\d\d-\d\d)(?:[Tt ]` + clock + `(?:[Zz]|[+-](?:[01]\d|2[0-3]):[0-5]\d)?)?|` + clock + `)`)
)

const clock = `(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d+)?`

func (r *reader) value() (any, error) {
	switch {
	case r.starts(`"""`):
		return r.long(`"`)
	case r.starts("'''"):
		return r.long("'")
	case r.starts(`"`):
		return r.basic()
	case r.starts("'"):
		return r.literal()
	case r.take("true"):
		return true, nil
	case r.take("false"):
		return false, nil
	case r.starts("["), r.starts("{"):
		if r.nested++; r.nested > maxNested {
			return nil, r.wrong("nested too deeply")
		}
		defer func() { r.nested-- }()
		if r.take("[") {
			return r.list()
		}
		r.at++
		return r.braces()
	}
	rest := r.text[r.at:min(len(r.text), r.at+2*maxDigits)]
	if match := tomlTime.FindStringSubmatch(rest); match != nil {
		if _, err := time.Parse(time.DateOnly, match[1]); match[1] != "" && (err != nil || strings.HasPrefix(match[1], "0000")) {
			return nil, r.wrong("no such day")
		}
		r.at += len(match[0])
		return Other(match[0]), nil
	}
	found := tomlNumber.FindString(rest)
	if found == "" || len(found) > maxDigits {
		return nil, r.wrong("no value")
	}
	r.at += len(found)
	return Other(found), nil
}

// between skips blanks, comments and line breaks in a list.
func (r *reader) between() error {
	for {
		r.blanks()
		if err := r.comment(); err != nil {
			return err
		}
		if !r.take("\n") {
			return nil
		}
	}
}

func (r *reader) list() (any, error) {
	found := []any{}
	for {
		if err := r.between(); err != nil {
			return nil, err
		}
		if r.take("]") {
			return found, nil
		}
		value, err := r.value()
		if err != nil {
			return nil, err
		}
		found = append(found, value)
		if err := r.between(); err != nil {
			return nil, err
		}
		if !r.take(",") && !r.starts("]") {
			return nil, r.wrong("the end of a list is missing")
		}
	}
}

func (r *reader) braces() (any, error) {
	found := newTable(r.section)
	r.blanks()
	if r.take("}") {
		found.closed = true
		return found, nil
	}
	for {
		r.blanks()
		if err := r.pair(found); err != nil {
			return nil, err
		}
		r.blanks()
		if r.take("}") {
			found.close()
			return found, nil
		}
		if !r.take(",") {
			return nil, r.wrong("the end of a table is missing")
		}
	}
}

// close a table with everything inside.
func (t *Table) close() {
	t.closed = true
	for _, value := range t.values {
		if inside, ok := value.(*Table); ok && !inside.closed {
			inside.close()
		}
	}
}

// Strings ---------------------------------------------------------------------

func (r *reader) literal() (string, error) {
	r.at++
	from := r.at
	for ; r.at < len(r.text); r.at++ {
		if one := r.text[r.at]; one == '\'' {
			r.at++
			return r.text[from : r.at-1], nil
		} else if forbidden(one) {
			return "", r.wrong("a control character")
		}
	}
	return "", r.wrong("the end of a text is missing")
}

func (r *reader) basic() (string, error) {
	r.at++
	var out strings.Builder
	for r.at < len(r.text) {
		switch one := r.text[r.at]; {
		case one == '"':
			r.at++
			return out.String(), nil
		case one == '\\':
			if err := r.escape(&out); err != nil {
				return "", err
			}
			continue
		case forbidden(one):
			return "", r.wrong("a control character")
		default:
			out.WriteByte(one)
		}
		r.at++
	}
	return "", r.wrong("the end of a text is missing")
}

// long texts can have several lines. Up to two quotation marks can stand directly before the end.
func (r *reader) long(mark string) (string, error) {
	r.at += 3
	r.take("\n")
	var out strings.Builder
	for r.at < len(r.text) {
		switch one := r.text[r.at]; {
		case r.starts(mark + mark + mark):
			r.at += 3
			for range 2 {
				if r.take(mark) {
					out.WriteString(mark)
				}
			}
			return out.String(), nil
		case one == '\\' && mark == `"`:
			if !r.joined() {
				if err := r.escape(&out); err != nil {
					return "", err
				}
			}
			continue
		case one != '\n' && forbidden(one):
			return "", r.wrong("a control character")
		default:
			out.WriteByte(one)
		}
		r.at++
	}
	return "", r.wrong("the end of a text is missing")
}

// joined skips a backslash at the end of a line, and all blanks and line breaks behind it.
func (r *reader) joined() bool {
	rest := strings.TrimLeft(r.text[r.at+1:], " \t")
	if !strings.HasPrefix(rest, "\n") {
		return false
	}
	r.at = len(r.text) - len(strings.TrimLeft(rest, " \t\n"))
	return true
}

func (r *reader) escape(out *strings.Builder) error {
	rest := r.text[r.at+1:]
	if rest == "" {
		return r.wrong("the end of a text is missing")
	}
	if at := strings.IndexByte(`btnfr"\`, rest[0]); at >= 0 {
		out.WriteByte("\b\t\n\f\r\"\\"[at])
		r.at += 2
		return nil
	}
	size := map[byte]int{'u': 4, 'U': 8}[rest[0]]
	if size == 0 || len(rest) <= size {
		return r.wrong("an unknown escape")
	}
	var found rune
	for _, one := range []byte(rest[1 : size+1]) {
		digit := strings.IndexByte("0123456789abcdef", one|0x20)
		if digit < 0 || one < '0' || found > utf8.MaxRune {
			return r.wrong("an unknown escape")
		}
		found = found<<4 + rune(digit)
	}
	if !utf8.ValidRune(found) {
		return r.wrong("an escape for no character")
	}
	out.WriteRune(found)
	r.at += size + 2
	return nil
}

// Package python reads programs in the language Python without running them: which functions and classes a file has, and the
// lists of texts that stand in the arguments of a call. It is strict, a file with a wrong syntax gives nothing.
//
// The files are from strangers. So the reader has the limits of the real one for everything that can be nested.
package python

import (
	"errors"
	"strings"
	"unicode/utf8"
)

// ErrSyntax means that the file is no correct program.
var ErrSyntax = errors.New("no correct program in Python")

// Unit is a function or a class.
type Unit struct {
	Name        string // with the names of those around it
	First, Last int    // lines
	Top         int    // the line of the first decorator, First without any
	IsClass     bool
	Functions   int // directly in it
}

// Program is a file that could be read.
type Program struct{ root *node }

// Parse a program. Its text has to be decoded already, see Decode.
func Parse(source string) (*Program, error) {
	if strings.IndexByte(source, 0) >= 0 || len(source) > 1<<30 {
		return nil, ErrSyntax
	}
	source = strings.ReplaceAll(strings.ReplaceAll(source, "\r\n", "\n"), "\r", "\n")
	tokens, ok := tokensOf(source)
	if !ok {
		return nil, ErrSyntax
	}
	p := &parser{source: source, tokens: tokens}
	root := p.program()
	if p.failed {
		return nil, ErrSyntax
	}
	return &Program{root}, nil
}

// maxName of a unit in bytes, with those around it. Otherwise one long name, repeated for everything in it, would fill the memory.
const maxName = 1000

// Units of the program. Those further down come first, and the one around others before them.
func (p *Program) Units() []Unit {
	type place struct {
		*node
		within string
	}
	var units []Unit
	below := []place{{p.root, ""}}
	for len(below) > 0 {
		one := below[len(below)-1]
		below = below[:len(below)-1]
		if one.kind == function || one.kind == class {
			name := one.within + one.text
			if len(name) > maxName {
				name = strings.ToValidUTF8(name[:maxName], "") + "…"
			}
			unit := Unit{Name: name, First: int(one.line), Last: int(one.last), Top: int(one.top), IsClass: one.kind == class}
			for _, child := range one.children {
				if child.kind == function {
					unit.Functions++
				}
			}
			units = append(units, unit)
			if one.within = name + "."; len(one.within) > maxName {
				one.within = name // it grows no further
			}
		}
		for _, child := range one.children {
			below = append(below, place{child, one.within})
		}
	}
	return units
}

// Lists gives the texts of each list that stands as an argument with one of these names. Of several, the innermost counts,
// and of those the last. An argument that is not there or no list has no entry. Every argument with such a name must be a
// plain value.
func (p *Program) Lists(names ...string) (map[string][]string, error) {
	found, wanted := map[string][]string{}, map[string]bool{}
	for _, name := range names {
		wanted[name] = true
	}
	level := []*node{p.root}
	for len(level) > 0 {
		var next []*node
		for _, one := range level {
			next = append(next, one.children...)
			if one.kind != argument || !wanted[one.text] {
				continue
			}
			value := one.children[0]
			if !value.isPlain() {
				return nil, ErrSyntax
			}
			delete(found, one.text)
			if value.kind == list {
				found[one.text] = value.texts()
			}
		}
		level = next
	}
	return found, nil
}

// Decode the bytes of a program, which can name its encoding in one of the first two lines.
func Decode(data []byte) (string, error) {
	text := string(data)
	encoding, marked := "utf-8", strings.HasPrefix(text, "\ufeff")
	text = strings.TrimPrefix(text, "\ufeff")
	rest := text
	for range 2 {
		at := strings.IndexAny(rest, "\r\n")
		first, after := rest, ""
		if at >= 0 {
			first, after = rest[:at], strings.TrimPrefix(rest[at+1:], "\n")
			if rest[at] == '\n' {
				after = rest[at+1:]
			}
		}
		start := strings.TrimLeft(first, " \t\f")
		if start != "" && start[0] != '#' {
			break
		}
		if named := encodingIn(start); named != "" {
			encoding = named
			break
		}
		rest = after
	}
	switch encoding {
	case "utf-8":
		if !utf8.ValidString(text) {
			return "", ErrSyntax
		}
		return text, nil
	case "iso-8859-1", "ascii", "cp1252", "iso-8859-15":
		if !marked {
			return oneByte(text, encoding)
		}
	}
	return "", ErrSyntax
}

// encodingIn a comment, in the form of PEP 263.
func encodingIn(comment string) string {
	for {
		_, rest, ok := strings.Cut(comment, "coding")
		if !ok {
			return ""
		}
		comment = rest
		if rest == "" || rest[0] != ':' && rest[0] != '=' {
			continue
		}
		rest = strings.TrimLeft(rest[1:], " \t")
		size := 0
		for size < len(rest) && (rest[size] < 0x80 && isPart(rest[size]) || rest[size] == '-' || rest[size] == '.') {
			size++
		}
		if size == 0 {
			continue
		}
		named := strings.Join(strings.FieldsFunc(strings.ToLower(rest[:size]), func(r rune) bool { return r == '-' || r == '_' }), "-")
		switch {
		case named == "":
			return "unknown"
		case named == "utf-8" || strings.HasPrefix(named, "utf-8-") || named == "utf8" || named == "utf" || named == "u8" || named == "cp65001":
			return "utf-8"
		case named == "us-ascii" || named == "646":
			return "ascii"
		case named == "latin-1" || named == "latin1" || named == "l1" || named == "iso8859-1" || named == "8859" || named == "cp819" ||
			strings.HasPrefix(named, "iso-8859-1-") || strings.HasPrefix(named, "latin-1-"):
			return "iso-8859-1"
		case named == "windows-1252" || named == "1252":
			return "cp1252"
		case named == "iso8859-15" || named == "latin-9" || named == "latin9" || named == "l9":
			return "iso-8859-15"
		}
		return named
	}
}

// The characters in which these encodings differ from ISO 8859-1. A zero has no character.
var (
	windows = []rune{0x20AC, 0, 0x201A, 0x0192, 0x201E, 0x2026, 0x2020, 0x2021, 0x02C6, 0x2030, 0x0160, 0x2039, 0x0152, 0, 0x017D, 0,
		0, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2013, 0x2014, 0x02DC, 0x2122, 0x0161, 0x203A, 0x0153, 0, 0x017E, 0x0178}
	latin9 = map[byte]rune{0xA4: 0x20AC, 0xA6: 0x0160, 0xA8: 0x0161, 0xB4: 0x017D, 0xB8: 0x017E, 0xBC: 0x0152, 0xBD: 0x0153, 0xBE: 0x0178}
)

func oneByte(text, encoding string) (string, error) {
	var out strings.Builder
	for at := range len(text) {
		one := rune(text[at])
		switch {
		case one < 0x80:
		case encoding == "ascii":
			return "", ErrSyntax
		case encoding == "cp1252" && one < 0xA0:
			if one = windows[one-0x80]; one == 0 {
				return "", ErrSyntax
			}
		case encoding == "iso-8859-15" && latin9[byte(one)] != 0:
			one = latin9[byte(one)]
		}
		out.WriteRune(one)
	}
	return out.String(), nil
}

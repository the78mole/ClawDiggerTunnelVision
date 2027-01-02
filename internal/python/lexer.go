package python

import (
	"slices"
	"strings"
	"unicode"
)

// The limits of the language, as its own interpreter has them.
const (
	maxIndent   = 100 // levels
	maxBrackets = 200 // inside of each other
	maxStrings  = 150 // formatted ones inside of each other
	maxFields   = 2   // fields inside of the format of a field
	maxDigits   = 4300
)

type kind uint8

const (
	end kind = iota
	newline
	indent
	dedent
	name   // also a word of the language, see keywords
	number // imaginary ones have the kind imaginary
	imaginary
	text   // a string without fields, with its prefix and quotes
	begin  // of a formatted string: the prefix and quotes
	middle // text in a formatted string
	finish // of a formatted string
	sign   // an operator or a bracket
)

type token struct {
	kind     kind
	from, to int32 // in the source
	line     int32
	last     int32 // the line in which it ends
}

// mode is a formatted string that has not ended. Its fields have the same tokens as the rest of a program.
type mode struct {
	quote    byte
	size     int  // of the quotes
	raw      bool // a backslash stands for itself
	inText   bool
	depth    int // open brackets in the string
	start    int // brackets that were open when the present field began, -1: no field
	inFormat bool
}

// lexer splits a program into its tokens.
type lexer struct {
	source   string
	at       int
	line     int32
	tokens   []token
	columns  []int // of the indentation. The second list takes a tab for one space, which shows a mix that means nothing
	others   []int
	brackets []byte
	modes    []mode
	failed   bool
}

var signs = []string{ // the long ones first
	"**=", "//=", ">>=", "<<=", "...",
	"!=", "%=", "&=", "**", "*=", "+=", "-=", "->", "//", "/=", ":=", "<<", "<=", "==", ">=", ">>", "@=", "^=", "|=",
	"%", "&", "(", ")", "*", "+", ",", "-", ".", "/", ":", ";", "<", "=", ">", "@", "[", "]", "^", "{", "|", "}", "~", "!",
}

// tokens of a program whose lines end with \n. ok: the program has no error that can be seen without the grammar.
func tokensOf(source string) (found []token, ok bool) {
	if source != "" && !strings.HasSuffix(source, "\n") {
		source += "\n"
	}
	l := &lexer{source: source, line: 1, columns: []int{0}, others: []int{0}, tokens: make([]token, 0, len(source)/4)}
	fresh := true // at the beginning of a line
	for !l.failed {
		if l.inText() {
			l.formatted()
			continue
		}
		blank := false
		if fresh {
			fresh, blank = false, l.indentation()
		}
		if l.at >= len(l.source) || l.failed {
			break
		}
		fresh = l.next(blank)
	}
	if l.failed || len(l.brackets) > 0 || len(l.modes) > 0 {
		return nil, false
	}
	for range len(l.columns) - 1 {
		l.add(dedent, l.at, l.line)
	}
	l.add(end, l.at, l.line)
	return l.tokens, true
}

func (l *lexer) inText() bool { return len(l.modes) > 0 && l.modes[len(l.modes)-1].inText }

func (l *lexer) add(kind kind, from int, line int32) {
	l.tokens = append(l.tokens, token{kind, int32(from), int32(l.at), line, l.line})
}

// peek gives the character after so many others, 0 at the end.
func (l *lexer) peek(after int) byte {
	if l.at+after < len(l.source) {
		return l.source[l.at+after]
	}
	return 0
}

// continued goes over a backslash at the end of a line.
func (l *lexer) continued() {
	if l.peek(1) != '\n' || l.at+2 >= len(l.source) {
		l.failed = true
		return
	}
	l.at += 2
	l.line++
}

// indentation reads the spaces in front of a line. blank: there is nothing else in it.
func (l *lexer) indentation() (blank bool) {
	column, other, first := 0, 0, 0
	for ; !l.failed; l.at++ {
		switch l.peek(0) {
		case ' ':
			column, other = column+1, other+1
			continue
		case '\t':
			column, other = (column/8+1)*8, other+1
			continue
		case '\f':
			column, other = 0, 0
			continue
		case '\\': // only the spaces of the first line count
			if first == 0 {
				first = column
			}
			l.continued()
			l.at--
			continue
		}
		break
	}
	if first > 0 {
		column, other = first, first
	}
	if next := l.peek(0); next == '#' || next == '\n' {
		return true
	}
	if len(l.brackets) > 0 || l.at >= len(l.source) || l.failed {
		return false
	}
	top := len(l.columns) - 1
	switch {
	case column == l.columns[top]:
		l.failed = other != l.others[top]
	case column > l.columns[top]:
		if l.failed = top+2 > maxIndent || other <= l.others[top]; !l.failed {
			l.columns, l.others = append(l.columns, column), append(l.others, other)
			l.add(indent, l.at, l.line)
		}
	default:
		for ; column < l.columns[top]; top-- {
			l.add(dedent, l.at, l.line)
		}
		l.columns, l.others = l.columns[:top+1], l.others[:top+1]
		l.failed = column != l.columns[top] || other != l.others[top]
	}
	return false
}

// next reads one token. fresh: it was the end of a line.
func (l *lexer) next(blank bool) (fresh bool) {
	for l.peek(0) == ' ' || l.peek(0) == '\t' || l.peek(0) == '\f' {
		l.at++
	}
	if l.peek(0) == '#' {
		l.at += strings.IndexByte(l.source[l.at:], '\n')
	}
	if l.at >= len(l.source) {
		return false
	}
	from, one := l.at, l.source[l.at]
	switch {
	case one == '\n':
		l.at++
		if !blank && len(l.brackets) == 0 {
			l.add(newline, from, l.line)
		}
		l.line++
		return true
	case one == '\\':
		l.continued()
	case isDigit(one) || one == '.' && isDigit(l.peek(1)):
		l.number()
	case one == '"' || one == '\'':
		l.quoted(from)
	case one == '_' || one >= 0x80 || isLetter(one):
		l.word()
	default:
		l.sign()
	}
	return false
}

func isDigit(one byte) bool  { return one >= '0' && one <= '9' }
func isLetter(one byte) bool { return one|0x20 >= 'a' && one|0x20 <= 'z' }
func isHex(one byte) bool    { return isDigit(one) || one|0x20 >= 'a' && one|0x20 <= 'f' }

func isPart(one byte) bool { return one == '_' || one >= 0x80 || isDigit(one) || isLetter(one) }

// word reads a name, or the string whose prefix it is.
func (l *lexer) word() {
	from, ascii := l.at, true
	for l.at < len(l.source) && isPart(l.source[l.at]) {
		ascii = ascii && l.source[l.at] < 0x80
		l.at++
	}
	if next := l.peek(0); (next == '"' || next == '\'') && l.at-from <= 2 {
		switch strings.ToLower(l.source[from:l.at]) {
		case "r", "b", "u", "f", "t", "br", "rb", "fr", "rf", "tr", "rt":
			l.quoted(from)
			return
		}
	}
	if !ascii && !isName(l.source[from:l.at]) {
		l.failed = true
	}
	l.add(name, from, l.line)
}

func isName(word string) bool {
	for at, r := range word {
		starts := r == '_' || unicode.IsLetter(r) || unicode.In(r, unicode.Nl, unicode.Other_ID_Start)
		if !starts && (at == 0 || !unicode.In(r, unicode.Mn, unicode.Mc, unicode.Nd, unicode.Pc, unicode.Other_ID_Continue)) {
			return false
		}
	}
	return true
}

// digits with single underscores between them. false: none, or an underscore too many.
func (l *lexer) digits(fits func(byte) bool) bool {
	for {
		if !fits(l.peek(0)) {
			return false
		}
		for fits(l.peek(0)) {
			l.at++
		}
		if l.peek(0) != '_' {
			return true
		}
		l.at++
	}
}

// digitsOf a number that begins with 0 and this letter.
func digitsOf(letter byte) func(byte) bool {
	switch letter {
	case 'x', 'X':
		return isHex
	case 'o', 'O':
		return func(one byte) bool { return one >= '0' && one <= '7' }
	case 'b', 'B':
		return func(one byte) bool { return one == '0' || one == '1' }
	}
	return nil
}

// wordsBehind a number may follow without a space.
var wordsBehind = []string{"and", "else", "for", "if", "in", "is", "or", "not"}

func (l *lexer) number() {
	from, kind := l.at, number
	if based := digitsOf(l.peek(1)); l.peek(0) == '0' && based != nil {
		l.at += 2
		if l.peek(0) == '_' {
			l.at++
		}
		l.failed = !l.digits(based) || isDigit(l.peek(0))
	} else {
		whole := l.peek(0) != '.'
		if whole {
			l.failed = !l.digits(isDigit)
		}
		written := strings.ReplaceAll(l.source[from:l.at], "_", "")
		if l.peek(0) == '.' {
			whole = false
			if l.at++; isDigit(l.peek(0)) && !l.digits(isDigit) {
				l.failed = true
			}
		}
		if l.peek(0)|0x20 == 'e' {
			signed := 1
			if l.peek(1) == '+' || l.peek(1) == '-' {
				signed = 2
			}
			if isDigit(l.peek(signed)) {
				l.at += signed
				whole, l.failed = false, !l.digits(isDigit) || l.failed
			} else if signed == 2 {
				l.failed = true
			}
		}
		if l.peek(0)|0x20 == 'j' {
			l.at++
			kind, whole = imaginary, false
		}
		if whole && (written[0] != '0' && len(written) > maxDigits || written[0] == '0' && strings.Trim(written, "0") != "") {
			l.failed = true
		}
	}
	if next := l.peek(0); next < 0x80 && isPart(next) {
		l.failed = l.failed || !slices.ContainsFunc(wordsBehind, func(word string) bool { return strings.HasPrefix(l.source[l.at:], word) })
	}
	l.add(kind, from, l.line)
}

// quoted reads a string, of a formatted one only the beginning.
func (l *lexer) quoted(from int) {
	prefix, quote, size, line := strings.ToLower(l.source[from:l.at]), l.source[l.at], 1, l.line
	if l.peek(1) == quote && l.peek(2) == quote {
		size = 3
	}
	l.at += size
	if strings.ContainsAny(prefix, "ft") {
		l.failed = len(l.modes) >= maxStrings-1
		l.modes = append(l.modes, mode{quote: quote, size: size, raw: strings.Contains(prefix, "r"), inText: true, start: -1})
		l.add(begin, from, line)
		return
	}
	for found := 0; found < size; l.at++ {
		if l.at >= len(l.source) {
			l.failed = true
			return
		}
		switch one := l.source[l.at]; {
		case one == quote:
			found++
			continue
		case one == '\n':
			if l.line++; size == 1 {
				l.failed = true
				return
			}
		case one == '\\':
			if l.at++; l.peek(0) == '\n' {
				l.line++
			}
		}
		found = 0
	}
	l.add(text, from, line)
}

// field begins with the brace at the present place.
func (l *lexer) field(m *mode) {
	m.start++
	l.failed = l.failed || m.start > maxFields
	m.inText = false
}

// formatted reads a part of a formatted string until the next field, or its end.
func (l *lexer) formatted() {
	m := &l.modes[len(l.modes)-1]
	if l.peek(0) == '{' && l.peek(1) != '{' {
		l.field(m)
		return
	}
	from, line := l.at, l.line
	quotes := strings.Repeat(string(m.quote), m.size)
	if strings.HasPrefix(l.source[l.at:], quotes) {
		l.at += m.size
		l.add(finish, from, line)
		l.modes = l.modes[:len(l.modes)-1]
		return
	}
	named := false // in the name of a character, \N{...}
	for ; ; l.at++ {
		if l.at >= len(l.source) {
			l.failed = true
			return
		}
		inFormat := m.inFormat && m.start >= 0
		switch one := l.source[l.at]; one {
		case '\n':
			if m.size == 1 {
				l.failed = true
				return
			}
			l.line++
		case m.quote:
			if strings.HasPrefix(l.source[l.at:], quotes) {
				l.add(middle, from, line)
				return
			}
		case '{':
			if l.peek(1) != '{' || inFormat {
				l.add(middle, from, line)
				l.field(m)
				return
			}
			l.at++
			l.add(middle, from, line)
			l.at++
			return
		case '}':
			if named {
				l.at++
				l.add(middle, from, line)
				return
			}
			if l.peek(1) == '}' && !inFormat && m.depth == 0 {
				l.at++
				l.add(middle, from, line)
				l.at++
				return
			}
			m.inText = false
			l.add(middle, from, line)
			return
		case '\\':
			switch next := l.peek(1); {
			case next == '{' || next == '}':
			case next == 'N' && !m.raw && l.peek(2) == '{':
				named = true
				l.at += 2
			case next == '\n':
				l.line++
				l.at++
			default:
				l.at++
			}
		}
	}
}

func openingOf(closing byte) byte {
	switch closing {
	case ')':
		return '('
	case ']':
		return '['
	}
	return '{'
}

func (l *lexer) sign() {
	from, found := l.at, ""
	for _, one := range signs {
		if strings.HasPrefix(l.source[l.at:], one) {
			found = one
			break
		}
	}
	if found == "" {
		l.failed = true
		return
	}
	one := found[0]
	if len(l.modes) > 0 {
		if m := &l.modes[len(l.modes)-1]; one == ':' && m.start >= 0 && m.depth-1 == m.start {
			l.at++ // also of ":=": here begins the format
			m.inText, m.inFormat = true, true
			l.add(sign, from, l.line)
			return
		}
	}
	l.at += len(found)
	l.add(sign, from, l.line)
	switch found {
	case "(", "[", "{":
		l.failed = len(l.brackets) >= maxBrackets
		l.brackets = append(l.brackets, one)
		if len(l.modes) > 0 {
			l.modes[len(l.modes)-1].depth++
		}
	case ")", "]", "}":
		open := len(l.brackets) - 1
		if open < 0 || l.brackets[open] != openingOf(one) {
			l.failed = true
			return
		}
		l.brackets = l.brackets[:open]
		if len(l.modes) == 0 {
			return
		}
		m := &l.modes[len(l.modes)-1]
		if m.depth--; m.depth < 0 {
			l.failed = true
		} else if one == '}' && m.depth == m.start {
			m.start--
			m.inText, m.inFormat = true, false
		}
	}
}

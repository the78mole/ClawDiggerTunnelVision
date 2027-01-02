package python

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type sort uint8

// Only what somebody asks for has a name of its own.
const (
	other sort = iota
	function
	class
	argument // of a call, with its name
	list
	tuple
	set
	dict
	word // a name
	attribute
	subscript
	starred
	call
	sum
	negative // or positive
	whole    // a number
	complexNumber
	constant // also text as bytes
	str
)

// node of the syntax tree. The children have the order of the syntax tree of Python itself.
type node struct {
	kind      sort
	text      string // a name or the content of a string
	line, top int32  // top: the first decorator
	last      int32  // only of functions and classes
	children  []*node
}

func newNode(kind sort, line int32, children ...*node) *node {
	return &node{kind: kind, line: line, children: children}
}

// canTake says whether a value can be assigned to this, or to everything in it.
func (n *node) canTake() bool {
	switch n.kind {
	case word, attribute, subscript:
		return true
	case tuple, list:
		return !slices.ContainsFunc(n.children, func(child *node) bool {
			return !child.canTake() && (child.kind != starred || !child.children[0].canTake())
		})
	}
	return false
}

func (n *node) canBeDeleted() bool {
	if n.kind == tuple || n.kind == list {
		return !slices.ContainsFunc(n.children, func(child *node) bool { return !child.canBeDeleted() })
	}
	return n.canTake()
}

func (n *node) isNumber() bool { return n.kind == whole || n.kind == complexNumber }

func (n *node) isSigned() bool { return n.isNumber() || n.kind == negative && n.children[0].isNumber() }

// isPlain says whether this is a value that can be read without running anything.
func (n *node) isPlain() bool {
	switch n.kind {
	case str, constant, whole, complexNumber:
		return true
	case list, tuple, set, dict:
		return !slices.ContainsFunc(n.children, func(child *node) bool { return !child.isPlain() })
	case call:
		return len(n.children) == 1 && n.children[0].kind == word && n.children[0].text == "set"
	case sum:
		return n.children[0].isSigned() && n.children[1].kind == complexNumber
	}
	return n.isSigned()
}

// texts in a list, without its other values.
func (n *node) texts() []string {
	found := []string{}
	for _, child := range n.children {
		if child.kind == str {
			found = append(found, child.text)
		}
	}
	return found
}

var escapes = map[byte]string{'\n': "", '\\': `\`, '\'': "'", '"': `"`, 'a': "\a", 'b': "\b", 'f': "\f", 'n': "\n", 'r': "\r", 't': "\t", 'v': "\v"}

// unescaped gives the content of a string. ok: it has no broken escape. Names of characters are not looked up.
func unescaped(source string, isBytes bool) (content string, ok bool) {
	if !strings.Contains(source, `\`) {
		return source, true
	}
	var out strings.Builder
	for {
		before, rest, found := strings.Cut(source, `\`)
		out.WriteString(before)
		if !found {
			return out.String(), true
		}
		if rest == "" { // in front of a field
			out.WriteString(`\`)
			return out.String(), true
		}
		one := rest[0]
		source = rest[1:]
		size := map[byte]int{'x': 2, 'u': 4, 'U': 8}[one]
		switch known, isKnown := escapes[one]; {
		case isKnown:
			out.WriteString(known)
		case one >= '0' && one <= '7':
			size = 1
			for size < 3 && size < len(rest) && rest[size] >= '0' && rest[size] <= '7' {
				size++
			}
			code, _ := strconv.ParseUint(rest[:size], 8, 16) // three digits at most
			out.WriteRune(rune(code))
			source = rest[size:]
		case size > 0 && (!isBytes || one == 'x'):
			if len(source) < size {
				return "", false
			}
			code, err := strconv.ParseUint(source[:size], 16, 32)
			if err != nil || code > utf8.MaxRune {
				return "", false
			}
			out.WriteRune(rune(code)) // half a pair becomes the replacement character
			source = source[size:]
		case one == 'N' && !isBytes:
			named, after, closed := strings.Cut(source, "}")
			if !closed || len(named) < 2 || named[0] != '{' {
				return "", false
			}
			out.WriteRune(utf8.RuneError)
			source = after
		default:
			out.WriteString(`\`)
			source = rest
		}
	}
}

package kicad

import (
	"fmt"
	"iter"
	"strings"
	"unicode/utf8"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

const (
	maxFile  = 40_000_000
	maxDepth = 100 // what follows goes through a tree by recursion
)

// fault says why a file cannot be read.
type fault struct {
	line int // 0: the file as a whole
	text string
}

func (f *fault) Error() string {
	if f.line == 0 {
		return f.text
	}
	return fmt.Sprintf("line %d: %s", f.line, f.text)
}

func unexpected() error { return &fault{text: "unexpected content"} }

// tree has all lists and texts of a file in their order. One flat list needs much less memory than an object for each of them,
// and a file can have millions.
type tree struct {
	text  string
	items []item
}

type item struct {
	start, end uint32 // place of a text
	next       uint32 // the item after this one and everything in it
	line       uint32 // of a list. For a text one of the following
}

const (
	plainText   = 0
	escapedText = 1<<32 - 1
)

// node is a list in brackets, or a text in one. A list begins with its name, then come texts and further lists. The zero value
// stands for a list that is missing, and has nothing in it.
type node struct {
	tree *tree
	at   uint32
}

// nothing is a file without content.
func nothing() node { return node{&tree{items: []item{{next: 1, line: 1}}}, 0} }

func (n node) exists() bool { return n.tree != nil }

func (n node) item() item { return n.tree.items[n.at] }

func (n node) line() int { return int(n.item().line) }

func (n node) isList() bool { kind := n.item().line; return kind != plainText && kind != escapedText }

// value of a text. ok: it is one.
func (n node) value() (text string, ok bool) {
	if !n.exists() || n.isList() {
		return "", false
	}
	found := n.item()
	text = n.tree.text[found.start:found.end]
	if found.line == escapedText {
		return unescaped(text), true
	}
	return text, true
}

func unescaped(text string) string {
	var out strings.Builder
	for {
		before, after, found := strings.Cut(text, `\`)
		out.WriteString(before)
		if !found {
			return out.String()
		}
		_, size := utf8.DecodeRuneInString(after)
		out.WriteString(after[:size])
		text = after[size:]
	}
}

// parts are the name and everything after it.
func (n node) parts() iter.Seq[node] {
	return func(yield func(node) bool) {
		if !n.exists() {
			return
		}
		for at, end := n.at+1, n.item().next; at < end; at = n.tree.items[at].next {
			if !yield(node{n.tree, at}) {
				return
			}
		}
	}
}

// part number i, or a missing one.
func (n node) part(i int) node {
	for one := range n.parts() {
		if i == 0 {
			return one
		}
		i--
	}
	return node{}
}

// textAt is part number i, if it is a text.
func (n node) textAt(i int) string {
	text, _ := n.part(i).value()
	return text
}

func (n node) name() string { return n.textAt(0) }

// first text, directly after the name.
func (n node) first() string { return n.textAt(1) }

// texts after the name.
func (n node) texts() iter.Seq[string] {
	return func(yield func(string) bool) {
		first := true
		for one := range n.parts() {
			if text, ok := one.value(); ok && !first && !yield(text) {
				return
			}
			first = false
		}
	}
}

// lists in this one.
func (n node) lists() iter.Seq[node] {
	return func(yield func(node) bool) {
		for one := range n.parts() {
			if one.isList() && !yield(one) {
				return
			}
		}
	}
}

// all lists with one of the names.
func (n node) all(names ...string) iter.Seq[node] {
	return func(yield func(node) bool) {
		for one := range n.lists() {
			called, ok := one.part(0).value()
			if !ok {
				continue
			}
			for _, name := range names {
				if called == name {
					if !yield(one) {
						return
					}
					break
				}
			}
		}
	}
}

func (n node) get(name string) node {
	for one := range n.all(name) {
		return one
	}
	return node{}
}

// textOf is the first text in the list with this name.
func (n node) textOf(name, otherwise string) string {
	for text := range n.get(name).texts() {
		return text
	}
	return otherwise
}

// numbersOf the list with this name. There are at least so many, the missing ones are 0.
func (n node) numbersOf(name string, atLeast int) []float64 {
	var found []float64
	for text := range n.get(name).texts() {
		if value, ok := number(text); ok && finite(value) {
			found = append(found, value)
		}
	}
	for len(found) < atLeast {
		found = append(found, 0)
	}
	return found
}

// flag can be "(dnp yes)", "(dnp)" or the word alone.
func (n node) flag(name string, otherwise bool) bool {
	if n.get(name).exists() {
		state := n.textOf(name, "yes")
		return state == "yes" || state == "true"
	}
	for text := range n.texts() {
		if text == name {
			return true
		}
	}
	return otherwise
}

// id stays the same when the element changes.
func (n node) id(otherwise string) string {
	for _, name := range []string{"uuid", "tstamp"} {
		if found := n.textOf(name, ""); found != "" {
			return found
		}
	}
	return otherwise
}

// parse without recursion, because the nesting comes from the pull request.
func parse(data []byte) (node, error) {
	t := &tree{text: snapshot.Decode(data)}
	line, counted, deep := 1, 0, 0
	var open []uint32
	fail := func(text string) (node, error) { return node{}, &fault{line, text} }
	for at := 0; at < len(t.text); {
		size := wordAt(t.text[at:])
		if size == 0 {
			_, size = utf8.DecodeRuneInString(t.text[at:])
			at += size
			continue
		}
		line += strings.Count(t.text[counted:at], "\n")
		counted = at
		here := uint32(len(t.items)) //nolint:gosec // less than the characters of the file, see maxFile
		switch t.text[at] {
		case '(':
			if len(open) == 0 && len(t.items) > 0 {
				return fail("text after the end")
			}
			if len(open) == maxDepth+1 && deep == 0 {
				deep = line
			}
			t.items = append(t.items, item{line: uint32(line)}) //nolint:gosec // as above
			open = append(open, here)
		case ')':
			if len(open) == 0 {
				return fail("bracket without a beginning")
			}
			t.items[open[len(open)-1]].next = here
			open = open[:len(open)-1]
		default:
			if len(open) == 0 {
				return fail("not in the format of KiCad 6 or later")
			}
			one := item{start: uint32(at), end: uint32(at + size), next: here + 1, line: plainText} //nolint:gosec // as above
			if t.text[at] == '"' {
				if size == 1 {
					return fail("quote without an end")
				}
				one.start, one.end = one.start+1, one.end-1
				if strings.Contains(t.text[one.start:one.end], `\`) {
					one.line = escapedText
				}
			}
			t.items = append(t.items, one)
		}
		at += size
	}
	if len(open) > 0 {
		line = int(t.items[open[len(open)-1]].line)
		return fail("bracket without an end")
	}
	if len(t.items) == 0 {
		line = 1
		return fail("bracket without an end")
	}
	if deep > 0 {
		line = deep
		return fail("nested too deeply")
	}
	return node{t, 0}, nil
}

// wordAt is the length of the bracket, the quoted text or the word at the beginning. 0: there is a space. A quote that is never
// closed counts alone.
func wordAt(text string) int {
	switch text[0] {
	case '(', ')':
		return 1
	case '"':
		for at := 1; at < len(text); at++ {
			if text[at] == '\\' {
				at++ // whatever follows belongs to the text
			} else if text[at] == '"' {
				return at + 1
			}
		}
		return 1
	}
	end := strings.IndexFunc(text, func(r rune) bool { return r == '(' || r == ')' || r == '"' || characters.IsSpace(r) })
	if end < 0 {
		return len(text)
	}
	return end
}

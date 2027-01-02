package requirements

import (
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/texts"
)

// maxCircles is the number of characters for the names in all circles together. Circles can share their requirements, so a small
// document could have a huge number of long ones.
const maxCircles = 10_000_000

// Texts of every kind of problem. The translations are in the package texts.
var Texts = map[string]string{
	"syntax":              "StrictDoc cannot read this document: a line is neither a node nor a field, or a text has no end (<<<).",
	"duplicate-uid":       "The UID {0} also exists at {1}.",
	"missing-target":      "{0} names {1} as {2}, but {1} does not exist.",
	"cycle":               "The parents form a circle: {0}.",
	"without-parent":      "{0} has no parent, although requirements of this level need one.",
	"lost-parent":         "{0} has no parent any more. Before the change it was {1}.",
	"without-code":        "No code names {0} any more. Before the change it was {1}.",
	"unapproved":          "{0} still has the status {1}, so nobody has approved it yet, but there is already code for it.",
	"scope-file":          "This file names {0} requirements for all of its code, more than {1}. Markers at the functions say where each is fulfilled.",
	"scope-many":          "One place names {0} requirements, more than {1}. It probably does too much.",
	"scope-places":        "{0} has {1} places in the code, more than {2}. It is probably too coarse and should be split.",
	"scope-line":          "The marker for {0} covers a single line in the function {1}. With scope=function, it says more.",
	"scope-block":         "The marker for {0} covers a block in the function {1}, which only has {2} lines. Up to {3} lines, scope=function says more.",
	"scope-small-block":   "The marker for {0} covers a block of {2} lines in the function {1}, fewer than {3}. A larger block or scope=function says more.",
	"unknown-requirement": "The code names the requirement {0}, which does not exist.",
}

// Problem in the documents or markers. Path is as git has it. Everything else can be shown.
type Problem struct {
	Rule string
	Path string
	Line int
	Key  []string // the rule and names. It is the same before and after the change, also if lines move

	values []string // for the gaps of the text
}

// NewProblem has the rule in front of its key.
func NewProblem(key []string, path string, line int, values ...string) Problem {
	for i := range key {
		key[i] = snapshot.Shown(key[i])
	}
	return Problem{key[0], path, line, key, values}
}

// Text in a language.
func (p Problem) Text(t texts.Texts) string {
	values := make([]any, len(p.values))
	for i, value := range p.values {
		values[i] = value
	}
	return t.Say(Texts[p.Rule], values...)
}

// identity makes one text of a key, in which the borders of the parts stay clear.
func identity(key []string) string {
	var out strings.Builder
	for _, part := range key {
		out.WriteString(strconv.Itoa(len(part)) + ":" + part)
	}
	return out.String()
}

// problems are what is wrong whatever the project wants. same: several in a row have the key of the one before.
func (t *Tree) problems(found func(one Problem, same bool)) {
	for _, document := range t.documents {
		if document.wrong > 0 {
			found(NewProblem([]string{"syntax", document.path}, document.path, document.wrong), false)
		}
	}
	for _, pair := range t.duplicates {
		for i, node := range pair {
			found(NewProblem([]string{"duplicate-uid", t.Project(node.Path), node.UID}, node.Path, node.Line, node.UID, pair[1-i].place()), i > 0)
		}
	}
	for _, document := range t.documents {
		for _, node := range document.nodes {
			for _, relation := range node.Relations {
				if !relation.inTree() || t.Find(node.Path, relation.Target) != nil {
					continue
				}
				name, shown := node.UID, node.UID
				if name == "" {
					name, shown = node.Path, node.Kind
				}
				found(NewProblem([]string{"missing-target", name, relation.Target}, node.Path, relation.Line, shown, relation.Target, relation.Kind), false)
			}
		}
	}
	t.circles(found)
	withNodes := map[string]bool{}
	for key := range t.nodes {
		withNodes[key.project] = true
	}
	for _, marker := range t.markers {
		if !withNodes[t.Project(marker.Path)] {
			continue
		}
		for _, uid := range marker.UIDs {
			if t.Find(marker.Path, uid) == nil && looksLikeUID(uid) {
				found(NewProblem([]string{"unknown-requirement", uid}, marker.Path, marker.Line, uid), false)
			}
		}
	}
}

// looksLikeUID tells a real one from an example in a comment or a test.
func looksLikeUID(text string) bool {
	count := utf8.RuneCountInString(text)
	return count >= 2 && count <= 100 && strings.ContainsFunc(text, unicode.IsDigit) &&
		!strings.ContainsFunc(text, func(one rune) bool { return !inUID(one) })
}

// circles follows the parents of every requirement. It keeps its own list of open ones, because a chain can be long.
func (t *Tree) circles(found func(one Problem, same bool)) {
	type step struct {
		node *Node
		next int // of its parents
	}
	const done = -1
	state, size := map[*Node]int{}, 0 // the place on the present way, or done
	for _, start := range t.requirements {
		if _, known := state[start]; known {
			continue
		}
		way := []step{{start, 0}}
		state[start] = 0
		for len(way) > 0 {
			last := &way[len(way)-1]
			parents := t.parents[last.node]
			if last.next == len(parents) {
				state[last.node] = done
				way = way[:len(way)-1]
				continue
			}
			parent := parents[last.next]
			last.next++
			place, known := state[parent]
			if !known {
				state[parent] = len(way)
				way = append(way, step{parent, 0})
				continue
			}
			if place == done || size > maxCircles {
				continue
			}
			names := make([]string, 0, len(way)-place+1)
			for _, one := range way[place:] {
				names = append(names, one.node.UID)
				size += len(one.node.UID) + 1
			}
			text := strings.Join(append(names, parent.UID), " -> ")
			slices.Sort(names)
			key := NewProblem(append([]string{"cycle"}, names...), "", 0).Key
			for i, one := range way[place:] {
				found(Problem{"cycle", one.node.Path, one.node.Line, key, []string{text}}, i > 0)
			}
		}
	}
}

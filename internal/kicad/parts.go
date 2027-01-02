package kicad

import (
	"fmt"
	"strings"
)

const maxItems = 2000 // lines of one kind in one file

// part is a component in a schematic or on a board, or an area on a board.
type part struct {
	line       int
	name       string
	properties ordered[string]
	place      string // changes when it is moved or turned
}

// properties are all fields. Boards before KiCad 8 keep reference and value as texts of the footprint.
func properties(n node) ordered[string] {
	var found ordered[string]
	for one := range n.all("property") {
		name, named := one.part(1).value()
		value, ok := one.part(2).value()
		if named && ok && !strings.HasPrefix(name, "ki_") {
			found.set(name, value)
		}
	}
	for one := range n.all("fp_text") {
		name := map[string]string{"reference": "Reference", "value": "Value"}[one.first()]
		if value, ok := one.part(2).value(); ok && name != "" && found.place(name) < 0 {
			found.set(name, value)
		}
	}
	return found.only(func(_, value string) bool { return value != "" && value != "~" })
}

func named(properties *ordered[string]) string {
	var found []string
	for name, value := range properties.all() {
		if value != "" {
			found = append(found, short(name)+" "+quoted(short(value)))
		}
	}
	return strings.Join(found, ", ")
}

// compareParts gives lines about the parts, and the IDs of those that are new or have other properties.
func compareParts(before, after *ordered[part]) (lines []string, touched map[string]bool) {
	touched = map[string]bool{}
	var moved []string
	for key, now := range after.all() {
		then, existed := before.get(key)
		if !existed {
			lines = append(lines, fmt.Sprintf("+ %s (line %d): %s", now.name, now.line, named(&now.properties)))
			touched[key] = true
			continue
		}
		var changes []string
		if then.name != now.name {
			changes = append(changes, "was "+then.name)
		}
		for _, name := range union(&then.properties, &now.properties) {
			was, _ := then.properties.get(name)
			is, _ := now.properties.get(name)
			if was != is {
				changes = append(changes, fmt.Sprintf("%s %s -> %s", short(name), quoted(short(was)), quoted(short(is))))
			}
		}
		if len(changes) > 0 {
			lines = append(lines, fmt.Sprintf("~ %s (line %d): %s", now.name, now.line, strings.Join(changes, "; ")))
			touched[key] = true
		}
		if then.place != now.place {
			moved = append(moved, fmt.Sprintf("%s (line %d)", now.name, now.line))
		}
	}
	for key, then := range before.all() {
		if after.place(key) < 0 {
			lines = append(lines, fmt.Sprintf("- %s: %s", then.name, named(&then.properties)))
		}
	}
	lines = limit(lines, "components")
	if len(moved) > 0 {
		lines = append(lines, "moved or turned: "+strings.Join(limit(moved, "components"), ", "))
	}
	return lines, touched
}

const cut = "are not listed here"

func limit(lines []string, kind string) []string {
	if len(lines) <= maxItems {
		return lines
	}
	return append(lines[:maxItems:maxItems], fmt.Sprintf("%d more %s %s", len(lines)-maxItems, kind, cut))
}

// element of a file that is only compared as a whole.
type element struct {
	kind string
	node node
}

func (e element) key() string {
	var out strings.Builder
	writeText(&out, e.kind)
	e.node.write(&out, asWritten)
	return out.String()
}

func compareOthers(before, after *counter[element]) []string {
	var lines []string
	for _, one := range []struct {
		sign  string
		found *counter[element]
	}{{"+", after.minus(before)}, {"-", before.minus(after)}} {
		for _, other := range one.found.all() {
			lines = append(lines, fmt.Sprintf("%s %s: %s", one.sign, other.value.kind, short(strings.Join(words(nil, other.value.node), " "))))
		}
	}
	return limit(lines, "elements")
}

// words are the texts of an element, without its place and look.
func words(found []string, n node) []string {
	switch n.name() {
	case "at", "effects", "uuid", "tstamp", "stroke", "fill", "size", "pts", "instances", "xy":
		return found
	}
	first := true
	for one := range n.parts() {
		if text, ok := one.value(); first {
			first = false
		} else if !ok {
			found = words(found, one)
		} else if text != "" {
			found = append(found, text)
		}
	}
	return found
}

func section(title string, lines []string) []string {
	if len(lines) == 0 {
		return nil
	}
	found := []string{title + ":"}
	for _, line := range lines {
		found = append(found, "  "+line)
	}
	return found
}

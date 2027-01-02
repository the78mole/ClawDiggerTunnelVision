package scopes

import (
	"bytes"
	"cmp"
	"slices"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/python"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/requirements"
)

// maxMeasured is the size of the largest file that is measured, in bytes. The syntax tree takes many times as much memory.
const maxMeasured = 400_000

// unit is a function or a class.
type unit struct {
	python.Unit
	above  int   // first line of the comments and decorators that stand right above it
	within *unit // the one of the same kind around it
}

func (u *unit) lines() int { return u.Last - u.First + 1 }

// code is what can be measured in one file.
type code struct {
	isRead    bool
	functions int
	units     [2][]*unit // the functions and the classes, each in the order of their lines
}

func isMeasured(path string) bool {
	return strings.HasSuffix(path, ".py") || strings.HasSuffix(path, ".pyi")
}

// measure a file. One that cannot be read has no units.
func measure(path string, data []byte) *code {
	found := &code{}
	if !isMeasured(path) || len(data) > maxMeasured {
		return found
	}
	text, err := python.Decode(data)
	if err != nil {
		return found
	}
	program, err := python.Parse(text)
	if err != nil {
		return found
	}
	found.isRead = true
	isComment := commentsIn(data)
	for _, one := range program.Units() {
		above := one.Top
		for above > 1 && above-2 < len(isComment) && isComment[above-2] {
			above--
		}
		if !one.IsClass {
			found.functions++
		}
		found.units[kindOf(one.IsClass)] = append(found.units[kindOf(one.IsClass)], &unit{one, above, nil})
	}
	for _, units := range found.units {
		slices.SortStableFunc(units, func(a, b *unit) int { return cmp.Compare(a.First, b.First) })
		var last *unit
		for _, one := range units {
			one.within = last.around(one.First)
			last = one
		}
	}
	return found
}

func kindOf(isClass bool) int {
	if isClass {
		return 1
	}
	return 0
}

// commentsIn says of every line whether it is a comment. The lines are those that the parser counts.
func commentsIn(data []byte) []bool {
	var found []bool
	data = bytes.ReplaceAll(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")), []byte("\r"), []byte("\n"))
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		found = append(found, bytes.HasPrefix(bytes.TrimLeft(line, " \t\v\f"), []byte("#")))
	}
	return found
}

// of gives the function or class that a marker stands for. It can stand in it or in a comment right above it.
func (c *code) of(marker *requirements.Marker) *unit {
	isClass := marker.Scope == "class"
	units := c.units[kindOf(isClass)]
	// What stands above one never contains the beginning of another.
	if next := after(units, marker.Line); next < len(units) && units[next].above <= marker.Line {
		return units[next]
	}
	return c.around(marker.Line, isClass)
}

// after gives the place of the first one that begins below a line.
func after(units []*unit, line int) int {
	place, _ := slices.BinarySearchFunc(units, line, func(one *unit, line int) int {
		if one.First <= line {
			return -1
		}
		return 1
	})
	return place
}

// around gives the smallest function, or class, that contains a line.
func (c *code) around(line int, isClass bool) *unit {
	units := c.units[kindOf(isClass)]
	if begun := after(units, line); begun > 0 {
		return units[begun-1].around(line)
	}
	return nil
}

// around gives the unit itself or the nearest one around it that has not ended in front of a line.
func (u *unit) around(line int) *unit {
	for u != nil && u.Last < line {
		u = u.within
	}
	return u
}

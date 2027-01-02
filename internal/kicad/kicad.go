// Package kicad reads the change of KiCad schematics and boards as components, connections and copper.
//
// A schematic or a board is a text file, but its diff mostly consists of coordinates and random IDs. Nobody can see in it which
// pin is connected to what. This package compares the two states of a file and describes the difference in words, with the lines
// of the file in which the elements stand.
//
// It only reads the files and needs no KiCad. It does not replace the checks of KiCad (ERC and DRC).
//
// @relation(REV-061, scope=file)
package kicad

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/report"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

const (
	schematicName, boardName = ".kicad_sch", ".kicad_pcb"
	maxDescribed             = 64_000_000 // bytes of all files. No model reads as much
)

// Change of a pull request with KiCad files.
type Change struct {
	Snapshot     *snapshot.Snapshot // without the files that are described in Lines
	TouchedFiles []string           // all changed files, also those
	Lines        []string
	Report       *report.Report // nil: there is no such file
}

// Undescribed is the change as it is.
func Undescribed(s *snapshot.Snapshot) (*Change, error) {
	touched, err := s.TouchedFiles()
	if err != nil {
		return nil, err
	}
	return &Change{Snapshot: s, TouchedFiles: slices.Clone(touched)}, nil
}

// Size is the number of lines to read, for the estimate of the cost.
func (c *Change) Size() (int, error) {
	changed, err := c.Snapshot.ChangedLines()
	if err != nil {
		return 0, err
	}
	size := len(c.Lines)
	for _, lines := range changed {
		size += len(lines)
	}
	return size, nil
}

// IsDescribed says whether the model gets a file with this name in words.
func IsDescribed(path string) bool { return kindOf(path) != "" }

// kindOf a file by the end of its name. A name that only consists of it does not count.
func kindOf(path string) string {
	name := strings.TrimLeft(path[strings.LastIndexByte(path, '/')+1:], ".")
	switch {
	case strings.HasSuffix(name, schematicName):
		return "schematic"
	case strings.HasSuffix(name, boardName):
		return "board"
	}
	return ""
}

// Read describes the changed schematics and boards. What it cannot read stays in the diff. Keep the result: it is not cheap.
func Read(s *snapshot.Snapshot) (*Change, error) {
	change, err := Undescribed(s)
	if err != nil {
		return nil, err
	}
	paths := slices.DeleteFunc(slices.Clone(change.TouchedFiles), func(path string) bool { return !IsDescribed(path) })
	if len(paths) == 0 {
		return change, nil
	}
	tree, err := s.Tree()
	if err != nil {
		return nil, err
	}
	earlier, later, err := renamed(s, paths)
	if err != nil {
		return nil, err
	}
	var done []string
	messages, size := []report.Message{}, 0
	for _, path := range paths {
		entry, exists := tree[path]
		if exists && !entry.Regular() {
			continue
		}
		if !exists {
			what := "deleted"
			if name, moved := later[path]; moved {
				what = "renamed to " + snapshot.Shown(name)
			}
			change.Lines, done = append(change.Lines, fmt.Sprintf("%s %s: %s", kindOf(path), snapshot.Shown(path), what)), append(done, path)
			continue
		}
		from, moved := earlier[path]
		if !moved {
			from = path
		}
		lines, err := describeIn(s, path, from, entry.Size)
		more := size
		for _, line := range lines {
			more += len(line)
		}
		if more > maxDescribed && err == nil {
			err = tooMuch()
		}
		var problem *fault
		if errors.As(err, &problem) {
			messages = append(messages, report.Message{Tool: "kicad", Path: path, Line: max(1, problem.line), Rule: "unreadable", Text: problem.Error()})
			continue
		} else if err != nil {
			return nil, err
		}
		change.Lines, done, size = append(change.Lines, lines...), append(done, path), more
	}
	change.Report = &report.Report{Tool: "kicad", Files: len(paths), State: state(change.Lines, len(messages), len(paths)), Messages: messages}
	options := s.Options
	options.Ignore = slices.Clone(options.Ignore)
	for _, path := range done {
		options.Ignore = append(options.Ignore, literal.Replace(path))
	}
	change.Snapshot = s.With(options)
	return change, nil
}

// literal makes a pattern of git that only fits this name.
var literal = strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`, "]", `\]`)

func state(lines []string, unreadable, files int) string {
	if unreadable > 0 {
		return fmt.Sprintf("failed: %d of %d files not readable", unreadable, files)
	}
	if slices.ContainsFunc(lines, func(line string) bool { return strings.HasSuffix(line, cut) }) {
		return fmt.Sprintf("failed: more than %d elements of a kind in one file, the rest is not described", maxItems)
	}
	return "ran"
}

// renamed gives the earlier names of the files, and the later ones of those that are gone.
func renamed(s *snapshot.Snapshot, paths []string) (earlier, later map[string]string, err error) {
	all, err := s.RenamedFiles()
	if err != nil {
		return nil, nil, err
	}
	earlier, later = map[string]string{}, map[string]string{}
	for _, path := range paths {
		if old, moved := all[path]; moved && kindOf(old) == kindOf(path) {
			earlier[path], later[old] = old, path
		}
	}
	return earlier, later, nil
}

func describeIn(s *snapshot.Snapshot, path, earlier string, size int) ([]string, error) {
	if size > maxFile {
		return nil, tooLarge()
	}
	old, existed, err := s.StartContent(earlier)
	if err != nil {
		return nil, err
	}
	data, err := s.Content(path)
	if err != nil {
		return nil, err
	}
	if !existed {
		return describe(path, earlier, nil, data)
	}
	return describe(path, earlier, &old, data)
}

// describe the difference. earlier is the path of the old state, which is nil for a new file.
func describe(path, earlier string, old *[]byte, data []byte) ([]string, error) {
	if kindOf(path) == "board" {
		return describeAs(path, earlier, old, data, boardOf, (*board).compare)
	}
	return describeAs(path, earlier, old, data, sheetOf, (*sheet).compare)
}

func describeAs[T any](path, earlier string, old *[]byte, data []byte, of func(node, *budget) (*T, error),
	compare func(now, before *T, costs *budget) ([]string, error)) ([]string, error) {
	version, now, err := load(path, data, of)
	if err != nil {
		return nil, err
	}
	then, hint := version, ""
	before, err := of(nothing(), new(budget))
	if err != nil {
		return nil, err
	}
	if old == nil {
		hint = " (new file)"
	} else if was, found, err := load(earlier, *old, of); err != nil {
		hint = fmt.Sprintf(" (the earlier state is not readable, %s, so everything counts as new)", err)
	} else {
		then, before = was, found
	}
	if earlier != path {
		hint += fmt.Sprintf(" (was %s)", snapshot.Shown(earlier))
	}
	var lines []string
	if then != version {
		lines = append(lines, fmt.Sprintf("version of the file format: %s -> %s", short(then), short(version)))
	}
	found, err := compare(now, before, new(budget))
	if err != nil {
		return nil, err
	}
	if lines = append(lines, found...); len(lines) == 0 {
		lines = []string{"no difference in what this program compares, for example only another order or look of the elements"}
	}
	for i, line := range lines {
		lines[i] = "  " + line
	}
	return append([]string{fmt.Sprintf("%s %s%s:", kindOf(path), snapshot.Shown(path), hint)}, lines...), nil
}

func tooLarge() error { return &fault{text: "the file is too large"} }

// load gives the version of the format and the content.
func load[T any](path string, data []byte, of func(node, *budget) (*T, error)) (version string, found *T, err error) {
	if len(data) > maxFile {
		return "", nil, tooLarge()
	}
	root, err := parse(data)
	if err != nil {
		return "", nil, err
	}
	if root.name() != path[strings.LastIndexByte(path, '.')+1:] {
		return "", nil, &fault{1, "not in the format of KiCad 6 or later"}
	}
	found, err = of(root, new(budget))
	return root.textOf("version", ""), found, err
}

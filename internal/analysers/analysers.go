// Package analysers runs the static analysers on the changed files of a commit.
//
// It has both sides. Run belongs to the engine: it chooses the files and keeps the messages on changed lines, and errors
// that make a file unreadable. CheckHere belongs to the container of the analysers, which has no keys and no network, because
// the analysers read files of strangers. Every analyser gets an empty folder with only the files it checks. It sees no
// configuration file of the pull request, which could silence a message.
//
// @relation(REV-108, scope=file)
package analysers

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/report"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

// MaxFile is the size in bytes up to which a file is checked.
const MaxFile = 2_000_000

// Row is a message of an analyser. The path is that of the repository.
type Row struct {
	Path       string
	Line       int
	Rule, Text string
}

// ErrNotInstalled means that the program of the analyser is missing.
var ErrNotInstalled = errors.New("not installed")

// OutputError means that the analyser did not deliver a readable result.
type OutputError struct{ Text string }

func (e *OutputError) Error() string { return e.Text }

// CheckFunc lets the analyser with this place in All read files. ErrNotInstalled and an OutputError become part of the
// report. Every other error ends the review.
type CheckFunc func(ctx context.Context, number int, files map[string][]byte) ([]Row, error)

// Run lets every analyser work that fits a changed file, also those for the additional rules in packs.
//
// @relation(REV-003, scope=function)
func Run(ctx context.Context, s *snapshot.Snapshot, check CheckFunc, packs []string) ([]report.Report, error) {
	changed, err := s.ChangedFiles()
	if err != nil {
		return nil, err
	}
	tree, err := s.Tree()
	if err != nil {
		return nil, err
	}
	var files, kinds []string
	for _, path := range changed {
		if !tree[path].Regular() || tree[path].Size > MaxFile {
			continue
		}
		as, err := readAs(s, path)
		if err != nil {
			return nil, err
		}
		files, kinds = append(files, path), append(kinds, as)
	}
	reports := []report.Report{}
	for number, one := range All {
		if one.List != "" || one.Pack != "" && !slices.Contains(packs, one.Pack) {
			continue
		}
		var chosen []string
		for i, path := range files {
			if one.Applies(kinds[i]) {
				chosen = append(chosen, path)
			}
		}
		if len(chosen) == 0 {
			continue
		}
		found, err := reportOf(ctx, s, check, number, chosen)
		if err != nil {
			return nil, err
		}
		reports = append(reports, found)
	}
	return reports, nil
}

// State of a report for an error of a check. known: the review can go on without it.
func State(err error) (state string, known bool) {
	var unusable *OutputError
	switch {
	case errors.Is(err, ErrNotInstalled):
		return "not installed", true
	case errors.As(err, &unusable):
		return "failed: " + unusable.Text, true
	}
	return "", false
}

func reportOf(ctx context.Context, s *snapshot.Snapshot, check CheckFunc, number int, paths []string) (report.Report, error) {
	made := report.Report{Tool: All[number].Name, Files: len(paths), State: "ran", Messages: []report.Message{}}
	files, err := contents(s, paths)
	if err != nil {
		return made, err
	}
	changed, err := s.ChangedLines()
	if err != nil {
		return made, err
	}
	found, err := check(ctx, number, files)
	var before map[string]bool
	if err == nil {
		before, err = brokenBefore(ctx, s, check, number, found, changed)
	}
	if err != nil {
		state, known := State(err)
		if !known {
			return made, err
		}
		made.State = state
		return made, nil
	}
	made.Messages = messages(All[number], found, files, changed, before)
	return made, nil
}

func contents(s *snapshot.Snapshot, paths []string) (map[string][]byte, error) {
	files, err := s.Contents(paths)
	if err != nil {
		return nil, err
	}
	for _, path := range paths {
		if _, known := files[path]; !known { // a name with a line break
			if files[path], err = s.Content(path); err != nil {
				return nil, err
			}
		}
	}
	return files, nil
}

// brokenBefore are the files that had a syntax error already before the change. An error on a changed line is new.
func brokenBefore(ctx context.Context, s *snapshot.Snapshot, check CheckFunc, number int, found []Row,
	changed map[string]map[int]bool,
) (map[string]bool, error) {
	before := map[string][]byte{}
	asked := map[string]bool{}
	for _, row := range found {
		if row.Rule != report.Syntax || changed[row.Path][row.Line] || asked[row.Path] {
			continue
		}
		asked[row.Path] = true
		if content, exists, err := s.BaseContent(row.Path); err != nil {
			return nil, err
		} else if exists {
			before[row.Path] = content
		}
	}
	broken := map[string]bool{}
	if len(before) == 0 {
		return broken, nil
	}
	earlier, err := check(ctx, number, before)
	for _, row := range earlier {
		if row.Rule == report.Syntax {
			broken[row.Path] = true
		}
	}
	return broken, err
}

func messages(one Analyser, found []Row, files map[string][]byte, changed map[string]map[int]bool, before map[string]bool) []report.Message {
	type place struct{ path, rule, text string }
	kept, seen, broken, places := []report.Message{}, map[report.Message]bool{}, map[string]bool{}, map[place]bool{}
	for _, row := range found {
		if row.Rule == report.Syntax {
			// One missing character often gives many errors. Templates are only readable after they are filled in.
			if before[row.Path] || broken[row.Path] || isTemplate(files[row.Path]) {
				continue
			}
			broken[row.Path] = true
		} else if !changed[row.Path][row.Line] {
			continue
		} else if one.everyLine && strings.Contains(row.Text, " (lines ") {
			where := place{row.Path, row.Rule, row.Text}
			if places[where] {
				continue
			}
			places[where] = true
		}
		message := report.Message{Tool: one.Name, Path: row.Path, Line: row.Line, Rule: row.Rule, Text: row.Text}
		if !seen[message] {
			seen[message] = true
			kept = append(kept, message)
		}
	}
	return kept
}

// isTemplate looks for marks of Jinja, Go and Handlebars. Such a file is only valid after they are filled in. "${{" is an
// expression in a workflow.
func isTemplate(data []byte) bool {
	if bytes.Contains(data, []byte("{%")) {
		return true
	}
	for from := 0; ; from++ {
		at := bytes.Index(data[from:], []byte("{{"))
		if at < 0 {
			return false
		}
		if from += at; from == 0 || data[from-1] != '$' {
			return true
		}
	}
}

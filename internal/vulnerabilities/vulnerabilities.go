// Package vulnerabilities finds packages with known vulnerabilities in what a repository uses, with published lists.
//
// For another language, three things are needed: a source in the package lists, a program that compares a file such as
// Cargo.lock with this list and prints a JSON object for every hit, and an entry with the name of the list in analysers.All.
//
// @relation(REV-078, REV-079, scope=file)
package vulnerabilities

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/analysers"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/report"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

// Texts of the findings: package, version, number of the entry and its title.
const (
	Known      = "`{0}` {1} has a known vulnerability: {2}, {3}"
	Unsound    = "`{0}` {1} can break memory safety without unsafe code: {2}, {3}"
	Fixed      = "Fixed in version {0}."
	NotFixed   = "There is no fixed version yet."
	OnlyOn     = "It only affects these systems: {0}."
	OtherNames = "Other names: {0}."
)

// Hit is a package with a known vulnerability.
type Hit struct {
	Path    string
	Line    int
	ID      string
	Package string
	Version string
	Title   string
	Fixed   []string
	Systems []string
	Aliases []string
	Unsound bool
}

// Result is what one analyser found.
type Result struct {
	Report   report.Report
	Hits     []Hit
	Complete bool            // otherwise nobody knows what is fixed
	Unread   map[string]bool // the same for single files
}

// Finder compares packages with the lists.
type Finder struct {
	// Refresh makes sure that the newest list is there, see lists.Lists. It gives the day of the last one if there is no newer
	// one to get. An analysers.OutputError becomes part of the report, every other error ends the review.
	Refresh func(ctx context.Context, name string) (day string, err error)
	Check   analysers.CheckFunc
}

// Concerns says whether the change touches a file with packages, also one that is left out as generated.
func Concerns(s *snapshot.Snapshot) (bool, error) {
	s = withIgnored(s)
	changed, err := s.ChangedFiles()
	if err != nil {
		return false, err
	}
	tree, err := s.Tree()
	return slices.ContainsFunc(changed, func(path string) bool {
		return tree[path].Regular() && slices.ContainsFunc(analysers.All, func(one analysers.Analyser) bool { return one.List != "" && one.Applies(path) })
	}), err
}

// withIgnored also counts the files that are left out. Files with packages are often among them, as generated.
func withIgnored(s *snapshot.Snapshot) *snapshot.Snapshot {
	options := s.Options
	options.Ignore = nil
	return s.With(options)
}

// Find what the change brings in, for a whole repository everything.
func (f Finder) Find(ctx context.Context, s *snapshot.Snapshot) ([]Result, error) {
	s = withIgnored(s)
	tree, err := s.Tree()
	if err != nil {
		return nil, err
	}
	var found []Result
	for number, one := range analysers.All {
		if one.List == "" {
			continue
		}
		var paths []string
		for path, entry := range tree {
			if entry.Regular() && one.Applies(path) {
				paths = append(paths, path)
			}
		}
		slices.Sort(paths)
		result, err := f.compare(ctx, s, number, paths)
		if err != nil {
			return nil, err
		}
		if result.Report.Files > 0 {
			found = append(found, result)
		}
	}
	return found, nil
}

func (f Finder) compare(ctx context.Context, s *snapshot.Snapshot, number int, paths []string) (Result, error) {
	one := analysers.All[number]
	after, before, err := changedOf(s, paths)
	result := Result{Complete: true, Unread: map[string]bool{},
		Report: report.Report{Tool: one.Name, Files: len(after), State: "ran", Messages: []report.Message{}}}
	if err != nil || len(after) == 0 {
		return result, err
	}
	for path, content := range after {
		if len(content) > analysers.MaxFile {
			result.Unread[path] = true
			delete(after, path)
			delete(before, path)
		}
	}
	maps.DeleteFunc(before, func(_ string, content []byte) bool { return len(content) > analysers.MaxFile })
	if err := f.fill(ctx, &result, number, after, before); err != nil {
		state, known := analysers.State(err)
		if !known {
			return result, err
		}
		result.Report.State, result.Complete, result.Hits, result.Unread = state, false, nil, map[string]bool{}
	}
	return result, nil
}

// changedOf gives the files that are not the same as before, with both states.
func changedOf(s *snapshot.Snapshot, paths []string) (after, before map[string][]byte, err error) {
	after, before = map[string][]byte{}, map[string][]byte{}
	if len(paths) == 0 {
		return after, before, nil
	}
	renamed := map[string]string{}
	if !s.IsWhole() {
		if renamed, err = s.RenamedFiles(); err != nil {
			return nil, nil, err
		}
	}
	for _, path := range paths {
		content, err := s.Content(path)
		if err != nil {
			return nil, nil, err
		}
		if s.IsWhole() {
			after[path] = content
			continue
		}
		earlier, moved := renamed[path]
		if !moved {
			earlier = path
		}
		old, existed, err := s.BaseContent(earlier)
		if err != nil {
			return nil, nil, err
		}
		if existed && bytes.Equal(content, old) {
			continue
		}
		after[path] = content
		if existed {
			before[path] = old
		}
	}
	return after, before, nil
}

func (f Finder) fill(ctx context.Context, result *Result, number int, after, before map[string][]byte) error {
	day, err := f.Refresh(ctx, analysers.All[number].List)
	if err != nil {
		return err
	}
	if day != "" {
		result.Report.State = "ran with the list of " + day
	}
	type same struct{ path, id, name, version string }
	// If the state before cannot be read, everything counts as new rather than getting lost.
	earlier, _, err := f.hits(ctx, number, before)
	if err != nil {
		return err
	}
	known := map[same]bool{}
	for _, hit := range earlier {
		known[same{hit.Path, hit.ID, hit.Package, hit.Version}] = true
	}
	hits, unread, err := f.hits(ctx, number, after)
	if err != nil {
		return err
	}
	result.Hits = slices.DeleteFunc(hits, func(hit Hit) bool { return known[same{hit.Path, hit.ID, hit.Package, hit.Version}] })
	maps.Copy(result.Unread, unread)
	if len(result.Unread) > 0 {
		names := slices.SortedFunc(maps.Keys(result.Unread), analysers.ComparePaths)
		for i, name := range names {
			names[i] = snapshot.Shown(name)
		}
		result.Report.State += ", could not read " + strings.Join(names, ", ")
	}
	return nil
}

// hits are the packages, and the files that the program cannot read.
func (f Finder) hits(ctx context.Context, number int, files map[string][]byte) ([]Hit, map[string]bool, error) {
	unread := map[string]bool{}
	if len(files) == 0 {
		return nil, unread, nil
	}
	rows, err := f.Check(ctx, number, files)
	if err != nil {
		return nil, nil, err
	}
	var found []Hit
	for _, row := range rows {
		if row.Rule == "" {
			unread[row.Path] = true
			continue
		}
		hit, err := hitOf(row)
		if err != nil {
			return nil, nil, err
		}
		found = append(found, hit)
	}
	slices.SortStableFunc(found, func(a, b Hit) int {
		return cmp.Or(compareBool(a.Unsound, b.Unsound), analysers.ComparePaths(a.Path, b.Path), cmp.Compare(a.Line, b.Line), cmp.Compare(a.ID, b.ID))
	})
	return found, unread, nil
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case b:
		return -1
	}
	return 1
}

// hitOf a row, whose text is what the program has printed.
func hitOf(row analysers.Row) (Hit, error) {
	var data struct {
		Package, Version, Title *string
		Fixed, Systems, Aliases *[]string
		Unsound                 *bool
	}
	err := json.Unmarshal([]byte(row.Text), &data)
	if err != nil || data.Package == nil || data.Version == nil || data.Title == nil || data.Fixed == nil || data.Systems == nil ||
		data.Aliases == nil || data.Unsound == nil {
		return Hit{}, &analysers.OutputError{Text: fmt.Sprintf("unexpected output: %.100q", row.Text)}
	}
	return Hit{row.Path, row.Line, row.Rule, *data.Package, *data.Version, *data.Title, *data.Fixed, *data.Systems, *data.Aliases, *data.Unsound}, nil
}

// Package requirements checks the tree of requirements in StrictDoc documents (.sdoc), without a language model.
//
// It has a small reader of its own. StrictDoc would load strictdoc_config.py, which is a program that a pull request could
// change, and it stops at the first error. Nothing here runs or loads anything from the repository.
//
// Only what the pull request causes is reported: the same checks run before and after the change, and what was wrong before is
// left out.
//
// @relation(REV-039, scope=file)
package requirements

import (
	"maps"
	"slices"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

// Trees of the requirements after and before the change.
type Trees struct{ After, Before *Tree }

// Result of the check.
type Result struct {
	Problems []Problem
	Tree     []string // the requirements that the change touches, with those around them
	Status   []string // requirements whose status the change could affect
	Scopes   []string // markers of the change with their size, which the package scopes finds
	Trees    *Trees   // nil: the change has nothing to do with requirements
}

// changes are the changed lines of the files, also in their order.
type changes struct {
	files  []string
	lines  map[string]map[int]bool
	sorted map[string][]int
}

func (c *changes) has(path string, line int) bool { return c.lines[path][line] }

func (c *changes) of(path string) []int {
	found, known := c.sorted[path]
	if !known {
		found = slices.Sorted(maps.Keys(c.lines[path]))
		c.sorted[path] = found
	}
	return found
}

func changesOf(s *snapshot.Snapshot) (*changes, error) {
	files, err := s.ChangedFiles()
	if err != nil {
		return nil, err
	}
	lines, err := s.ChangedLines()
	return &changes{files, lines, map[string][]int{}}, err
}

// Check compares the requirements before and after the change.
//
// needParent are patterns for the UIDs of those that need a parent. nil: the other requirements of the document decide, which is
// not the same as an empty list. names: also check the status, nil: do not. scopes: give the trees of every change, also of one
// that only takes lines away from the code.
func Check(s *snapshot.Snapshot, needParent []string, names *config.StatusNames, scopes bool) (*Result, error) {
	touched, err := s.TouchedFiles()
	if err != nil {
		return nil, err
	}
	all, err := s.Names()
	if err != nil {
		return nil, err
	}
	isDocument := func(path string) bool { return strings.HasSuffix(path, ".sdoc") }
	changed := slices.ContainsFunc(touched, isDocument)
	if !changed && !slices.ContainsFunc(all, isDocument) {
		return &Result{}, nil
	}
	projects, err := NewProjects(s)
	if err != nil {
		return nil, err
	}
	after, err := NewTree(s, projects)
	if err != nil {
		return nil, err
	}
	lines, err := changesOf(s)
	if err != nil {
		return nil, err
	}
	linked := linkedBy(lines, after)
	if !scopes && names == nil && !changed && len(linked) == 0 {
		removed, err := s.RemovedLines()
		if err != nil || !slices.ContainsFunc(removed, func(line string) bool { return strings.Contains(line, "@relation") }) {
			return &Result{}, err
		}
	}
	base, err := s.WithoutSince().Reversed() // its head is the base
	if err != nil {
		return nil, err
	}
	before, err := NewTree(base, projects)
	if err != nil {
		return nil, err
	}
	c := &comparison{after: after, before: before, lines: lines}
	problems, err := c.fresh()
	if err != nil {
		return nil, err
	}
	problems = append(append(problems, c.withoutParent(needParent)...), c.withoutCode()...)
	result := &Result{Problems: problems, Tree: c.show(linked), Trees: &Trees{after, before}}
	if names != nil {
		unapproved, reported := c.unapproved(names)
		result.Problems = append(result.Problems, unapproved...)
		lost, err := c.lost(s, projects)
		if err != nil {
			return nil, err
		}
		result.Status = c.status(slices.Concat(c.changed(), nodesOf(linked, after), lost), reported, names)
	}
	return result, nil
}

// link is a requirement that the code names. The UID can also be unknown.
type link struct{ path, uid string }

// linkedBy the changed code: for every changed line the nearest marker above it, and those for the whole file.
func linkedBy(lines *changes, tree *Tree) []link {
	byFile, files := map[string][]*Marker{}, []string{}
	for _, marker := range tree.markers {
		if _, changed := lines.lines[marker.Path]; !changed {
			continue
		}
		if byFile[marker.Path] == nil {
			files = append(files, marker.Path)
		}
		byFile[marker.Path] = append(byFile[marker.Path], marker)
	}
	var found []link
	known := map[link]bool{}
	add := func(marker *Marker) {
		for _, uid := range marker.UIDs {
			if one := (link{marker.Path, uid}); !known[one] {
				known[one] = true
				found = append(found, one)
			}
		}
	}
	for _, path := range files {
		var ofFile, others []*Marker
		for _, marker := range byFile[path] {
			if marker.WholeFile() {
				ofFile = append(ofFile, marker)
			} else {
				others = append(others, marker)
			}
		}
		next := 0
		for i, number := range lines.of(path) {
			from := next
			for next < len(others) && others[next].Line <= number {
				next++
			}
			if next > from { // otherwise it is the same marker as for the line before
				add(others[next-1])
			}
			if i == 0 {
				for _, marker := range ofFile {
					add(marker)
				}
			}
		}
	}
	return found
}

func nodesOf(linked []link, tree *Tree) []*Node {
	var found []*Node
	known := map[*Node]bool{nil: true}
	for _, one := range linked {
		if node := tree.Find(one.path, one.uid); !known[node] {
			known[node] = true
			found = append(found, node)
		}
	}
	return found
}

// comparison of the trees after and before the change.
type comparison struct {
	after, before *Tree
	lines         *changes
}

// fresh are the problems that were not there before the change.
func (c *comparison) fresh() ([]Problem, error) {
	old := map[string]bool{}
	c.before.problems(func(one Problem, same bool) {
		if !same {
			old[identity(one.Key)] = true
		}
	})
	var found []Problem
	var failed error
	chosen := map[string]int{} // the place in found, or -1 for one that does not count
	at := -1
	c.after.problems(func(one Problem, same bool) {
		if known := same; !known {
			id := identity(one.Key)
			if at, known = chosen[id]; !known {
				at = -1
				if isNew, err := c.isNew(one, old[id]); err != nil {
					failed = err
				} else if isNew {
					at = len(found)
					found = append(found, one)
				}
				chosen[id] = at
				return
			}
		}
		// The same problem can stand in several places, and a changed line fits best.
		if at >= 0 && c.lines.has(one.Path, one.Line) && !c.lines.has(found[at].Path, found[at].Line) {
			found[at] = one
		}
	})
	return found, failed
}

// isNew says whether a problem counts. A name that stands in a file of another kind does not have to be a mistake.
func (c *comparison) isNew(one Problem, before bool) (bool, error) {
	if before || one.Rule != "missing-target" && one.Rule != "unknown-requirement" {
		return !before, nil
	}
	elsewhere, err := c.after.isElsewhere(one.Key[len(one.Key)-1])
	return !elsewhere, err
}

// family counts the requirements of one kind in a document.
type family struct{ all, orphans int }

// needsParent is decided by the settings. Without them, by the other requirements of the document before the change.
//
// @relation(REV-116, scope=function)
func (c *comparison) needsParent(patterns []string) func(*Node) bool {
	if patterns != nil {
		globs := make([]glob, 0, len(patterns))
		for _, pattern := range patterns {
			globs = append(globs, newGlob(pattern))
		}
		return func(node *Node) bool {
			return slices.ContainsFunc(globs, func(one glob) bool { return one.matches(node.UID) })
		}
	}
	type group struct{ path, kind, uid string } // without the UID: all of them
	families := map[group]family{}
	for _, document := range c.before.documents {
		for _, node := range document.nodes {
			if node.UID == "" {
				continue
			}
			for _, key := range []group{{node.Path, node.Kind, ""}, {node.Path, node.Kind, node.UID}} {
				one := families[key]
				if one.all++; len(c.before.parents[node]) == 0 {
					one.orphans++
				}
				families[key] = one
			}
		}
	}
	return func(node *Node) bool {
		all, same := families[group{node.Path, node.Kind, ""}], families[group{node.Path, node.Kind, node.UID}]
		return all.all-same.all >= 2 && all.orphans == same.orphans
	}
}

func (c *comparison) withoutParent(patterns []string) (found []Problem) {
	needsParent := c.needsParent(patterns)
	for _, node := range c.after.requirements {
		// A parent that does not exist has a message of its own.
		if len(c.after.parents[node]) > 0 || slices.ContainsFunc(node.Relations, func(one Relation) bool { return one.Kind == "Parent" }) {
			continue
		}
		old := c.before.Find(node.Path, node.UID)
		if old != nil && len(c.before.parents[old]) == 0 {
			continue
		}
		if old != nil && patterns == nil {
			var names []string
			for _, parent := range c.before.parents[old] {
				names = append(names, parent.UID)
			}
			found = append(found, NewProblem([]string{"lost-parent", node.UID}, node.Path, node.Line, node.UID, strings.Join(names, ", ")))
		} else if needsParent(node) {
			found = append(found, NewProblem([]string{"without-parent", node.UID}, node.Path, node.Line, node.UID))
		}
	}
	return found
}

func (c *comparison) withoutCode() (found []Problem) {
	for _, node := range c.after.requirements {
		if old := c.before.places[node.UID]; len(old) > 0 && len(c.after.places[node.UID]) == 0 {
			found = append(found, NewProblem([]string{"without-code", node.UID}, node.Path, node.Line, node.UID, at(old[0].Path, old[0].Line)))
		}
	}
	return found
}

// unapproved are requirements without an approval that have code since this change.
//
// @relation(REV-133, scope=function)
func (c *comparison) unapproved(names *config.StatusNames) (found []Problem, reported map[*Node]bool) {
	reported = map[*Node]bool{}
	for _, node := range c.after.requirements {
		markers := c.after.NamedBy(node)
		if len(markers) == 0 || names.Stage(node.Status) != "proposed" {
			continue
		}
		if old := c.before.Same(node, c.after); old != nil && names.Stage(old.Status) == "proposed" && len(c.before.NamedBy(old)) > 0 {
			continue
		}
		marker := markers[max(0, slices.IndexFunc(markers, func(one *Marker) bool { return c.lines.has(one.Path, one.Line) }))]
		reported[node] = true
		found = append(found, NewProblem([]string{"unapproved", c.after.Project(node.Path), node.UID}, marker.Path, marker.Line, node.UID, node.Status))
	}
	return found, reported
}

// lost are requirements whose code or tests lost lines. Such lines only exist in the state before the change.
func (c *comparison) lost(s *snapshot.Snapshot, projects *Projects) ([]*Node, error) {
	if s.IsWhole() {
		return nil, nil
	}
	back, err := s.Reversed()
	if err != nil {
		return nil, err
	}
	start := c.before
	if s.Since != "" { // an earlier push can have added what this one removes
		if start, err = NewTree(back, projects); err != nil {
			return nil, err
		}
	}
	lines, err := changesOf(back)
	if err != nil {
		return nil, err
	}
	var found []*Node
	for _, old := range nodesOf(linkedBy(lines, start), start) {
		if node := c.after.Same(old, start); node != nil {
			found = append(found, node)
		}
	}
	return found, nil
}

// changed are the requirements with a changed line.
func (c *comparison) changed() (found []*Node) {
	for _, node := range c.after.requirements {
		numbers := c.lines.of(node.Path)
		if first, _ := slices.BinarySearch(numbers, node.Line); first < len(numbers) && numbers[first] <= node.LastLine {
			found = append(found, node)
		}
	}
	return found
}

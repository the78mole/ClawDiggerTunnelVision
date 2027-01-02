// Package scopes measures how much code a @relation marker covers, without a language model.
//
// A marker for a whole file says little about where a requirement is fulfilled, and one for a single line says little about how.
// Counting is done here. Whether enough of a function or a file serves the requirement is a question for the model, which gets
// the numbers.
//
// Only Python files are measured inside, because only Python can be read here without another program. They are never run.
//
// @relation(REV-140, scope=file)
package scopes

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/requirements"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

// maxCompared is how many problems of one file are compared with earlier ones. Only an invented file has so many.
const maxCompared = 5_000_000

var test = regexp.MustCompile(`(?:^|/)(?:tests?|testing|__tests__|spec)/|(?:^|/)test_[^/]*$|(?:_test|\.test|\.spec|Tests?)\.` + characters.Word + `+$`)

// place is a marker that begins a scope.
type place struct {
	*requirements.Marker
	lines int // of a block, without its markers, 0 for everything else
}

// placesOf the markers of one file, with the length of their blocks. The end of a block is no place of its own.
func placesOf(markers []*requirements.Marker) []place {
	var found []place
	begun := map[string]int{} // where in found a block begins that has no end yet
	for _, marker := range markers {
		uids := strings.Join(marker.UIDs, ",")
		if marker.Scope != "range_end" {
			if marker.Scope == "range_start" {
				begun[uids] = len(found)
			}
			found = append(found, place{marker, 0})
		} else if at, ok := begun[uids]; ok {
			delete(begun, uids)
			found[at].lines = marker.Line - found[at].Line - 1
		}
	}
	return found
}

// state has the markers of one commit.
type state struct {
	tree   *requirements.Tree
	limits config.ScopeLimits
	places map[string][]place
}

func newState(tree *requirements.Tree, limits config.ScopeLimits) *state {
	byFile := map[string][]*requirements.Marker{}
	for _, marker := range tree.Markers() { // they have the order of their lines
		byFile[marker.Path] = append(byFile[marker.Path], marker)
	}
	s := &state{tree, limits, map[string][]place{}}
	for path, markers := range byFile {
		s.places[path] = placesOf(markers)
	}
	return s
}

func (s *state) code(paths []string) (map[string]*code, error) {
	found := map[string]*code{}
	wanted := slices.DeleteFunc(slices.Clone(paths), func(path string) bool { return s.places[path] == nil || !isMeasured(path) })
	return found, s.tree.Each(wanted, maxMeasured, func(path string, data []byte) { found[path] = measure(path, data) })
}

// uidOf gives the UID that a requirement of another state has in this one.
func (s *state) uidOf(path, uid string, other *state) string {
	if node := other.tree.Find(path, uid); node != nil {
		if same := s.tree.Same(node, other.tree); same != nil {
			return same.UID
		}
	}
	return uid
}

// unique names of several markers, in their order.
func unique(markers []*requirements.Marker) []string {
	var found []string
	known := map[string]bool{}
	for _, marker := range markers {
		for _, uid := range marker.UIDs {
			if !known[uid] {
				known[uid] = true
				found = append(found, uid)
			}
		}
	}
	return found
}

// wholeFile gives the markers that stand for all code of a file.
func (s *state) wholeFile(path string) (found []*requirements.Marker) {
	for _, one := range s.places[path] {
		if one.WholeFile() {
			found = append(found, one.Marker)
		}
	}
	return found
}

// inCode gives the places that fulfil a requirement, without the tests.
func (s *state) inCode(node *requirements.Node) []*requirements.Marker {
	return slices.DeleteFunc(slices.Clone(s.tree.NamedBy(node)), func(marker *requirements.Marker) bool {
		return marker.Scope == "range_end" || test.MatchString(marker.Path)
	})
}

// finding is a problem with the requirements that it is about.
type finding struct {
	uids    []string
	problem requirements.Problem
}

func isOfUnit(scope string) bool { return scope == "function" || scope == "class" }

// crowded are functions, classes and blocks that name too many requirements, also if several markers share them.
func (s *state) crowded(path string, measured *code, changed map[int]bool) (found []finding) {
	type group struct {
		unit    *unit
		markers []*requirements.Marker
	}
	var groups []group
	for _, one := range s.places[path] {
		if one.WholeFile() {
			continue
		}
		if !isOfUnit(one.Scope) {
			groups = append(groups, group{nil, []*requirements.Marker{one.Marker}})
			continue
		}
		unit := measured.of(one.Marker)
		if len(groups) > 0 {
			// Where nothing is measured, and above a function, markers in lines next to each other belong together.
			group := &groups[len(groups)-1]
			last := group.markers[len(group.markers)-1]
			if last.Scope == one.Scope && unit == group.unit && (unit != nil || one.Line-last.Line <= 1) {
				group.markers = append(group.markers, one.Marker)
				continue
			}
		}
		groups = append(groups, group{unit, []*requirements.Marker{one.Marker}})
	}
	for _, group := range groups {
		uids := unique(group.markers)
		if len(uids) <= s.limits.MaxUIDs {
			continue
		}
		marker := group.markers[max(0, slices.IndexFunc(group.markers, func(one *requirements.Marker) bool { return changed[one.Line] }))]
		found = append(found, finding{uids, requirements.NewProblem(append([]string{"scope-many"}, uids...), path, marker.Line,
			strconv.Itoa(len(uids)), strconv.Itoa(s.limits.MaxUIDs))})
	}
	return found
}

// small are blocks and lines in a function for which another scope says more.
func (s *state) small(path string, measured *code) (found []finding) {
	for _, one := range s.places[path] {
		unit := measured.around(one.Line, false)
		if unit == nil || one.Scope != "line" && (one.Scope != "range_start" || one.lines == 0) {
			continue
		}
		rule, values := "", []string{strings.Join(one.UIDs, ", "), unit.Name}
		switch {
		case one.Scope == "line":
			rule = "scope-line"
		case unit.lines() <= s.limits.LongFunction:
			rule, values = "scope-block", append(values, strconv.Itoa(unit.lines()), strconv.Itoa(s.limits.LongFunction))
		case one.lines < s.limits.MinBlock:
			rule, values = "scope-small-block", append(values, strconv.Itoa(one.lines), strconv.Itoa(s.limits.MinBlock))
		default:
			continue
		}
		found = append(found, finding{one.UIDs, requirements.NewProblem(append([]string{rule, unit.Name}, one.UIDs...), path, one.Line, values...)})
	}
	return found
}

// Check gives what the change makes worse, and the scopes that it sets, with numbers for the model.
func Check(s *snapshot.Snapshot, after, before *requirements.Tree, limits config.ScopeLimits) (problems []requirements.Problem, lines []string, err error) {
	fresh, old := newState(after, limits), newState(before, limits)
	changed, err := s.ChangedLines()
	if err != nil {
		return nil, nil, err
	}
	files, err := s.ChangedFiles()
	if err != nil {
		return nil, nil, err
	}
	paths := slices.DeleteFunc(slices.Clone(files), func(path string) bool { return changed[path] == nil || fresh.places[path] == nil })
	names, earlier := map[string]string{}, map[string]*code{}
	if !s.IsWhole() {
		renamed, err := s.RenamedFiles()
		if err != nil {
			return nil, nil, err
		}
		for _, path := range paths {
			if names[path] = path; renamed[path] != "" {
				names[path] = renamed[path]
			}
		}
		if earlier, err = old.code(slices.Sorted(maps.Values(names))); err != nil {
			return nil, nil, err
		}
	}
	measured, err := fresh.code(paths)
	if err != nil {
		return nil, nil, err
	}
	of := func(all map[string]*code, path string) *code {
		if one := all[path]; one != nil {
			return one
		}
		return &code{}
	}
	for _, path := range paths {
		was := names[path]
		if was == "" {
			was = path
		}
		now, then := of(measured, path), of(earlier, was)
		markers := fresh.wholeFile(path)
		if count := len(unique(markers)); count > max(limits.MaxUIDs, len(unique(old.wholeFile(was)))) {
			problems = append(problems, requirements.NewProblem([]string{"scope-file"}, path, markers[0].Line, strconv.Itoa(count), strconv.Itoa(limits.MaxUIDs)))
		}
		problems = append(problems, worse(fresh.crowded(path, now, changed[path]), old.crowded(was, then, nil), fresh, old, changed[path])...)
		problems = append(problems, worse(fresh.small(path, now), old.small(was, then), fresh, old, changed[path])...)
	}
	type spot struct {
		path string
		line int
	}
	reported := map[spot]bool{}
	for _, one := range problems {
		if one.Rule != "scope-many" { // which says nothing about how much code the marker covers
			reported[spot{one.Path, one.Line}] = true
		}
	}
	problems = append(problems, scattered(fresh, old, changed, limits)...)
	count := 0
	for _, path := range paths {
		for _, one := range fresh.places[path] {
			if !changed[path][one.Line] {
				continue
			}
			line := described(one, of(measured, path), limits)
			if line == "" {
				continue
			}
			if count++; count > requirements.MaxShown {
				continue
			}
			if reported[spot{path, one.Line}] {
				line += requirements.Reported
			}
			lines = append(lines, line)
		}
	}
	if count == 0 {
		return problems, nil, nil
	}
	lines = append([]string{fmt.Sprintf("A function is long from %d lines on. A block in a function has at least %d lines. "+
		"Classes and files: at least %d %% of the functions serve the requirement.", limits.LongFunction+1, limits.MinBlock, limits.MinShare)}, lines...)
	if count > requirements.MaxShown {
		lines = append(lines, fmt.Sprintf("%d more", count-requirements.MaxShown))
	}
	return problems, lines, nil
}

// worse gives the problems of one file without those that it had before, each of which stands for one of now.
//
// Another UID for the same requirement, or another name of the function, is no news.
func worse(found, earlier []finding, fresh, old *state, changed map[int]bool) (problems []requirements.Problem) {
	if len(found) == 0 {
		return nil
	}
	left := newLeftovers(earlier)
	for _, isChanged := range []bool{false, true} { // a changed line is rather the new one
		for _, one := range found {
			if changed[one.problem.Line] != isChanged {
				continue
			}
			was := make([]string, 0, len(one.uids))
			for _, uid := range one.uids {
				was = append(was, old.uidOf(one.problem.Path, uid, fresh))
			}
			if !left.take(was) {
				problems = append(problems, one.problem)
			}
		}
	}
	return problems
}

// leftovers are the requirements of earlier problems for which no present one stands yet, the smallest sets first.
type leftovers struct {
	sets     []map[string]bool // nil: taken
	with     map[string][]int  // the sets that contain a UID
	all      []int
	compared int
}

func newLeftovers(earlier []finding) *leftovers {
	l := &leftovers{with: map[string][]int{}}
	for _, one := range earlier {
		set := map[string]bool{}
		for _, uid := range one.uids {
			set[uid] = true
		}
		l.sets = append(l.sets, set)
	}
	slices.SortStableFunc(l.sets, func(a, b map[string]bool) int { return len(a) - len(b) })
	for i, set := range l.sets {
		l.all = append(l.all, i)
		for uid := range set {
			l.with[uid] = append(l.with[uid], i)
		}
	}
	return l
}

// take the first set that contains all of these. false: there is none, or it is empty. So a marker without any UID always counts
// as a new one.
func (l *leftovers) take(uids []string) bool {
	rarest, rare := l.all, ""
	for _, uid := range uids {
		if sets := l.with[uid]; rare == "" || len(sets) < len(rarest) {
			rarest, rare = sets, uid
		}
	}
	// What is taken at the beginning is never looked at again.
	for len(rarest) > 0 && l.sets[rarest[0]] == nil {
		rarest = rarest[1:]
	}
	if rare == "" {
		l.all = rarest
	} else {
		l.with[rare] = rarest
	}
	for _, at := range rarest {
		if l.compared++; l.compared > maxCompared {
			return false
		}
		if set := l.sets[at]; set != nil && !slices.ContainsFunc(uids, func(uid string) bool { return !set[uid] }) {
			if len(set) == 0 {
				return false
			}
			l.sets[at] = nil
			return true
		}
	}
	return false
}

// scattered are requirements with too many places in the code, and more than before.
func scattered(fresh, old *state, changed map[string]map[int]bool, limits config.ScopeLimits) (problems []requirements.Problem) {
	for _, node := range fresh.tree.Requirements() {
		if len(fresh.tree.NamedBy(node)) <= limits.MaxPlaces {
			continue
		}
		markers := fresh.inCode(node)
		if len(markers) <= limits.MaxPlaces {
			continue
		}
		// A new UID alone is no new place.
		if earlier := old.tree.Same(node, fresh.tree); earlier != nil && len(old.inCode(earlier)) >= len(markers) {
			continue
		}
		marker := markers[max(0, slices.IndexFunc(markers, func(one *requirements.Marker) bool { return changed[one.Path][one.Line] }))]
		problems = append(problems, requirements.NewProblem([]string{"scope-places", fresh.tree.Project(node.Path), node.UID}, marker.Path, marker.Line,
			node.UID, strconv.Itoa(len(markers)), strconv.Itoa(limits.MaxPlaces)))
	}
	return problems
}

// described is one marker with what can be counted, or nothing if there is nothing to judge.
func described(one place, measured *code, limits config.ScopeLimits) string {
	size := ""
	switch one.Scope {
	case "file":
		size = "functions not counted"
		if measured.isRead {
			size = fmt.Sprintf("%d functions in the file", measured.functions)
		}
	case "class":
		size = "methods not counted"
		if unit := measured.of(one.Marker); unit != nil {
			size = fmt.Sprintf("class %s with %d methods", unit.Name, unit.Functions)
		}
	case "function":
		unit := measured.of(one.Marker)
		if measured.isRead && (unit == nil || unit.lines() <= limits.LongFunction) {
			return ""
		}
		size = "lines not counted"
		if unit != nil {
			size = fmt.Sprintf("function %s with %d lines", unit.Name, unit.lines())
		}
	case "range_start":
		if one.lines == 0 {
			return ""
		}
		size = fmt.Sprintf("%d lines", one.lines)
		if unit := measured.around(one.Line, false); unit != nil {
			size += fmt.Sprintf(" of the function %s with %d lines", unit.Name, unit.lines())
		}
	default:
		return ""
	}
	line := fmt.Sprintf("%s:%d scope=%s %s: %s", snapshot.Shown(one.Path), one.Line, one.Scope, strings.Join(one.UIDs, ", "), size)
	return strings.ReplaceAll(line, "`", "'")
}

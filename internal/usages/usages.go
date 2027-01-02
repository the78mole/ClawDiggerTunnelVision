// Package usages finds where the names that a change defines, alters or removes are used elsewhere.
//
// This is a text search over many languages, not a compiler. It gives the model places to look at and never leads to a finding
// by itself.
package usages

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

const (
	maxNames  = 40
	maxPlaces = 8
	many      = 40 // a name with more places is too common to say anything
	maxMargin = 300
	maxText   = 120
)

// Parts of the expressions below. In SQL, upper and lower case are the same.
const (
	w          = characters.Word
	space      = characters.Space
	name       = `([A-Za-z_]` + w + `{3,})`
	i          = characters.I
	create     = `(?i:CREATE` + space + `+(?:OR` + space + `+REPLACE` + space + `+)?(?:TABLE|V` + i + `EW|FUNCT` + i + `ON))`
	notExists  = `(?i:` + i + `F` + space + `+NOT` + space + `+EX` + i + `STS)`
	parameters = `<(?:[^()<>]|<(?:[^()<>]|<[^()<>]*>)*>)*>` // of types, such as "<K, List<V>>"
)

var (
	definition = regexp.MustCompile(`\A[ \t]*(?:(?:export|default|pub(?:\([` + characters.WordClass + `:` + characters.SpaceClass + `]+\))?|` +
		`public|private|protected|internal|static|final|abstract|async|unsafe|inline|constexpr|extern|virtual|override|readonly|declare)` + space + `+)*` +
		`(?:def|fn|func|fun|function|class|struct|enum|union|trait|interface|type|const|static|let|var|val|` +
		`namespace|module|macro_rules!|#` + space + `*define|` + create + `)` + space + `+` +
		`(?:mut` + space + `+|\([^)]*\)` + space + `*|` + notExists + space + `+)?` + name)
	// A function in C style, or a constant in capitals, both only at the left margin.
	margin = regexp.MustCompile(`\A(?:(?:[` + characters.WordClass + `:]+(?:` + parameters + `)?[` + characters.SpaceClass + `*&]+)+` +
		`(?:` + w + `+::)*` + name + space + `*\([^;=]*\z|([A-Z][A-Z0-9_]{3,})` + space + `*(?::[^=]+)?=(?:[^=]|\z))`)
	local = regexp.MustCompile(`\A[ \t]+(?:let|var|val|const)` + characters.After)

	everywhere = []string{"main", "__init__"}
	statements = []string{"return", "else", "if", "for", "while", "switch", "case", "throw", "new", "delete", "using", "import", "from", "print"}
)

// Usage is a name with the places outside of the changed lines.
type Usage struct {
	Name    string
	Removed bool // no longer defined on a changed line
	Places  []string
	Total   int
}

// defined gives the name that a line defines, but not a local variable.
func defined(line string) string {
	if match := definition.FindStringSubmatch(line); match != nil {
		if local.MatchString(line) {
			return ""
		}
		return match[1]
	}
	line = characters.First(line, maxMargin)
	end := strings.IndexFunc(line, func(one rune) bool { return !characters.IsWord(one) })
	if end > 0 && slices.Contains(statements, line[:end]) {
		return ""
	}
	if match := margin.FindStringSubmatch(line); match != nil {
		return match[1] + match[2]
	}
	return ""
}

// block is a line that begins something, judged by the indentation.
type block struct {
	depth  int
	line   string
	above  *block
	name   string // that of the next one around it that defines something
	isDone bool
}

// around gives the name of this block or of the nearest one above it that has one.
func (b *block) around() string {
	var way []*block
	for ; b != nil && !b.isDone; b = b.above {
		way = append(way, b)
		if b.name = defined(b.line); b.name != "" {
			break
		}
	}
	found := ""
	if b != nil {
		found = b.name
	}
	for _, one := range way {
		one.name, one.isDone = found, true
	}
	return found
}

// touched gives for each of these lines the name that it defines, or that of the function or type around it.
func touched(lines []string, numbers []int) []string {
	var found []string
	var open []*block // around the present line, each one further to the right than the one before
	below := func(depth int) int {
		return sort.Search(len(open), func(at int) bool { return open[at].depth >= depth })
	}
	for number, line := range lines {
		if len(numbers) == 0 {
			break
		}
		text := characters.StripLeft(line)
		depth := utf8.RuneCountInString(line) - utf8.RuneCountInString(text)
		if numbers[0] == number+1 {
			numbers = numbers[1:]
			name := defined(line)
			outside := depth
			if text == "" {
				outside++
			}
			if outer := below(outside); name == "" && outer > 0 {
				name = open[outer-1].around()
			}
			if name != "" {
				found = append(found, name)
			}
		}
		if text = characters.StripRight(text); text == "" || text == "{" {
			continue
		}
		one := &block{depth: depth, line: line}
		if open = open[:below(depth)]; len(open) > 0 {
			one.above = open[len(open)-1]
		}
		open = append(open, one)
	}
	return found
}

// names that the change touches in their order, and whether each was removed.
func names(s *snapshot.Snapshot) (order []string, removed map[string]bool, err error) {
	removed = map[string]bool{}
	add := func(name string, gone bool) {
		if _, known := removed[name]; !known {
			order = append(order, name)
			removed[name] = gone
		}
	}
	changed, err := s.ChangedLines()
	if err != nil {
		return nil, nil, err
	}
	files, err := s.ChangedFiles()
	if err != nil {
		return nil, nil, err
	}
	for _, path := range files {
		if numbers, ok := changed[path]; ok {
			regular, err := s.IsRegular(path)
			if err != nil {
				return nil, nil, err
			}
			if !regular || len(numbers) == 0 {
				continue
			}
			data, err := s.Content(path)
			if err != nil {
				return nil, nil, err
			}
			if snapshot.IsBinary(data) {
				continue
			}
			for _, name := range touched(snapshot.SplitLines(data), slices.Sorted(maps.Keys(numbers))) {
				add(name, false)
			}
		}
	}
	lines, err := s.RemovedLines()
	if err != nil {
		return nil, nil, err
	}
	for _, line := range lines {
		if name := defined(line); name != "" {
			add(name, true)
		}
	}
	return order, removed, nil
}

// Find places outside of the changed lines. Removed names come first.
func Find(s *snapshot.Snapshot) ([]Usage, error) {
	order, removed, err := names(s)
	if err != nil {
		return nil, err
	}
	changed, err := s.ChangedLines()
	if err != nil {
		return nil, err
	}
	order = slices.DeleteFunc(order, func(name string) bool { return slices.Contains(everywhere, name) })
	sort.SliceStable(order, func(a, b int) bool { return removed[order[a]] && !removed[order[b]] })
	var found []Usage
	for _, name := range order[:min(len(order), maxNames)] {
		hits, err := s.Word(name)
		if err != nil {
			return nil, err
		}
		usage := Usage{Name: name, Removed: removed[name]}
		for _, hit := range hits {
			if changed[hit.Path][hit.Line] || defined(hit.Text) == name {
				continue
			}
			if usage.Total++; usage.Total > many {
				break
			}
			if len(usage.Places) < maxPlaces {
				usage.Places = append(usage.Places, fmt.Sprintf("%s:%d: %s", snapshot.Shown(hit.Path), hit.Line, characters.First(characters.Strip(hit.Text), maxText)))
			}
		}
		if usage.Total > 0 && usage.Total <= many {
			found = append(found, usage)
		}
	}
	return found, nil
}

// Text for the model.
func Text(usages []Usage) []string {
	var lines []string
	for _, usage := range usages {
		state, more := "changed", ""
		if usage.Removed {
			state = "removed or renamed"
		}
		if usage.Total > len(usage.Places) {
			more = fmt.Sprintf(", first %d shown", len(usage.Places))
		}
		lines = append(lines, fmt.Sprintf("%s (%s, %d places%s)", usage.Name, state, usage.Total, more))
		for _, place := range usage.Places {
			lines = append(lines, "  "+place)
		}
	}
	return lines
}

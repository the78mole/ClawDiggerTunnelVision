package analysers

import (
	"maps"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// What a workflow of GitHub says: values, and the rows of the matrix of a job.

const (
	maxMatrix = 256     // as many jobs as GitHub starts from one matrix
	maxWork   = 1 << 26 // characters that are looked at for one file. An alias can make a small one very large
	maxInside = 300     // mappings inside of each other
	nodeWork  = 64      // what one value costs besides its text
	stepWork  = 256     // the same for a step in one job of a matrix
)

// work limits what a hostile file can cost.
type work struct {
	left int
	deep bool // mappings are too far inside of each other, for example through an alias that contains itself
}

func (w *work) over() bool { return w.deep || w.left < 0 }

type pair struct {
	name  string
	value *yaml.Node
}

// follow an alias.
func follow(node *yaml.Node) *yaml.Node {
	for node != nil && node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	return node
}

// pairs of a mapping. In YAML a name can also be a list or a mapping. GitHub knows no such names.
func pairs(node *yaml.Node) []pair {
	if node = follow(node); node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	found := make([]pair, 0, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		if name := follow(node.Content[i]); name.Kind == yaml.ScalarNode {
			found = append(found, pair{name.Value, follow(node.Content[i+1])})
		}
	}
	return found
}

// child follows the names. Of two values with the same name, the first one counts.
func child(node *yaml.Node, names ...string) *yaml.Node {
	node = follow(node)
	for _, name := range names {
		if node == nil || node.Kind != yaml.MappingNode {
			return nil
		}
		content := node.Content
		node = nil
		for i := 0; i+1 < len(content); i += 2 {
			if key := follow(content[i]); key.Kind == yaml.ScalarNode && key.Value == name {
				node = follow(content[i+1])
				break
			}
		}
	}
	return node
}

// items of a list. Another value is a list of one.
func items(node *yaml.Node) []*yaml.Node {
	if node = follow(node); node == nil {
		return nil
	}
	if node.Kind != yaml.SequenceNode {
		return []*yaml.Node{node}
	}
	found := make([]*yaml.Node, len(node.Content))
	for i, one := range node.Content {
		found[i] = follow(one)
	}
	return found
}

// textIn a value. Lists give one element per line.
func textIn(node *yaml.Node) string {
	var words []string
	for _, item := range items(node) {
		if item.Kind == yaml.ScalarNode {
			words = append(words, item.Value)
		}
	}
	return strings.Join(words, "\n")
}

// replace matches, unless there is no value for them. If that is too much work, the result is empty.
func replace(pattern *regexp.Regexp, text string, w *work, value func(groups []string) (string, bool)) string {
	matches := pattern.FindAllStringSubmatchIndex(text, -1)
	if matches == nil {
		return text
	}
	var out strings.Builder
	done := 0
	for _, match := range matches {
		groups := make([]string, len(match)/2)
		for i := range groups {
			if match[2*i] >= 0 {
				groups[i] = text[match[2*i]:match[2*i+1]]
			}
		}
		put, known := value(groups)
		if !known {
			put = groups[0]
		}
		if w.left -= match[1] - done + len(put); w.left < 0 {
			return ""
		}
		out.WriteString(text[done:match[0]])
		out.WriteString(put)
		done = match[1]
	}
	out.WriteString(text[done:])
	return out.String()
}

// row has the values of one job of a matrix, such as "a.b" for matrix.a.b.
type row map[string]string

// flat adds a value to a row, with a name of its own for everything inside of a mapping.
func (r row) flat(name string, node *yaml.Node, inside int, w *work) {
	if w.left -= len(name) + nodeWork; w.over() {
		return
	}
	if node == nil || node.Kind != yaml.MappingNode {
		text := textIn(node)
		w.left -= len(text)
		r[name] = text
		return
	}
	if inside == maxInside {
		w.deep = true
		return
	}
	for _, one := range pairs(node) {
		r.flat(name+"."+one.name, one.value, inside+1, w)
	}
}

// entry is an element of "include" or "exclude".
func entry(node *yaml.Node, w *work) row {
	found := row{}
	for _, one := range pairs(node) {
		found.flat(one.name, one.value, 0, w)
	}
	return found
}

func (r row) contains(other row) bool {
	for name, text := range other {
		if own, known := r[name]; !known || own != text {
			return false
		}
	}
	return true
}

// changedBy says whether the other one has a different value for a name of this one.
func (r row) changedBy(other row) bool {
	for name, text := range other {
		if own, known := r[name]; known && own != text {
			return true
		}
	}
	return false
}

// rowsOf a matrix are the values of every job. An expression in place of a list leaves its name open.
func rowsOf(matrix *yaml.Node, w *work) []row {
	rows := product(matrix, w)
	var excluded []row
	for _, item := range items(child(matrix, "exclude")) {
		if one := entry(item, w); len(one) > 0 {
			excluded = append(excluded, one)
		}
	}
	w.left -= len(rows) * len(excluded)
	rows = slices.DeleteFunc(rows, func(one row) bool { return slices.ContainsFunc(excluded, one.contains) })
	original := make([]row, len(rows))
	for i, one := range rows {
		original[i] = maps.Clone(one)
	}
	added := items(child(matrix, "include"))
	for _, item := range added[:min(len(added), maxMatrix)] {
		one, fits := entry(item, w), false
		// GitHub adds an entry to every job whose own values it does not change, else it is a job of its own.
		for i, first := range original {
			if w.left -= len(one); !first.changedBy(one) {
				fits = true
				maps.Copy(rows[i], one)
			}
		}
		if !fits {
			rows = append(rows, one)
		}
	}
	if len(rows) == 0 {
		return []row{{}}
	}
	return rows
}

// product combines the values of all lists. The last list changes fastest.
func product(matrix *yaml.Node, w *work) []row {
	var lists [][]row
	for _, one := range pairs(matrix) {
		if one.name == "include" || one.name == "exclude" || one.value.Kind != yaml.SequenceNode {
			continue
		}
		list := []row{}
		for _, item := range items(one.value) {
			if w.over() { // with aliases, a small file can name the same long list thousands of times
				return nil
			}
			w.left--
			values := row{}
			values.flat(one.name, item, 0, w)
			list = append(list, values)
		}
		if len(list) == 0 {
			return nil
		}
		lists = append(lists, list)
	}
	if len(lists) == 0 {
		return nil
	}
	places := make([]int, len(lists))
	var rows []row
	for len(rows) < maxMatrix && !w.over() {
		one := row{}
		for i, place := range places {
			w.left -= len(lists[i][place]) + 1
			maps.Copy(one, lists[i][place])
		}
		rows = append(rows, one)
		at := len(places) - 1
		for ; at >= 0; at-- {
			if places[at]++; places[at] < len(lists[at]) {
				break
			}
			places[at] = 0
		}
		if at < 0 {
			break
		}
	}
	return rows
}

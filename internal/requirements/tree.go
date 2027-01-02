package requirements

import (
	"slices"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

const (
	maxDocuments = 1000
	maxDocument  = 2_000_000  // bytes of one
	maxTogether  = 50_000_000 // bytes of all. The tree takes several times as much memory
	maxLine      = 2000       // characters of a line of code in which a marker or a UID is looked for
)

// Files that are no code. They can show a marker as an example.
var prose = []string{".sdoc", ".sgra", ".md", ".rst", ".txt", ".adoc", ".html"}

// Marker is a comment in the code that names requirements.
type Marker struct {
	Path  string
	Line  int
	UIDs  []string
	Scope string
}

// WholeFile says whether it stands for all code of its file.
func (m *Marker) WholeFile() bool { return m.Scope == "file" }

// place says where a name counts: every StrictDoc project of the repository has names of its own.
type place struct{ project, name string }

type document struct {
	path  string
	nodes []*Node
	wrong int // the first line that cannot be read, or 0
}

// Tree has all requirements of one commit.
type Tree struct {
	snapshot  *snapshot.Snapshot
	projects  *Projects
	documents []document
	byPath    map[string][]*Node

	nodes, mids       map[place]*Node
	duplicates        [][2]*Node
	requirements      []*Node
	parents, children map[*Node][]*Node

	markers []*Marker
	places  map[string][]*Marker // by what stands in the code, in any project
	named   map[*Node][]*Marker

	elsewhere map[string]bool
	titles    map[*Tree]map[place]*Node
}

// NewTree reads the documents and the markers of a commit.
func NewTree(s *snapshot.Snapshot, projects *Projects) (*Tree, error) {
	t := &Tree{snapshot: s, projects: projects, byPath: map[string][]*Node{}, nodes: map[place]*Node{}, mids: map[place]*Node{},
		parents: map[*Node][]*Node{}, children: map[*Node][]*Node{}, places: map[string][]*Marker{}, named: map[*Node][]*Marker{},
		titles: map[*Tree]map[place]*Node{}}
	names, err := s.Names()
	if err != nil {
		return nil, err
	}
	tree, err := s.Tree()
	if err != nil {
		return nil, err
	}
	var paths []string
	size := 0
	for _, path := range names {
		entry := tree[path]
		if !strings.HasSuffix(path, ".sdoc") || !entry.Regular() || entry.Size > maxDocument || !projects.chosen(path) {
			continue
		}
		if size += entry.Size; size > maxTogether || len(paths) == maxDocuments {
			break
		}
		paths = append(paths, path)
	}
	if err := s.Each(paths, t.add); err != nil {
		return nil, err
	}
	t.link()
	return t, t.readMarkers()
}

func (t *Tree) add(path string, data []byte) {
	nodes, wrong := read(path, data)
	t.documents = append(t.documents, document{path, nodes, wrong})
	t.byPath[path] = nodes
	project := t.Project(path)
	for _, node := range nodes {
		if node.MID != "" {
			t.mids[place{project, node.MID}] = node
		}
		if node.UID == "" {
			continue
		}
		if !noRequirement[node.Kind] {
			t.requirements = append(t.requirements, node)
		}
		if first, exists := t.nodes[place{project, node.UID}]; exists {
			t.duplicates = append(t.duplicates, [2]*Node{first, node})
		} else {
			t.nodes[place{project, node.UID}] = node
		}
	}
}

func (t *Tree) link() {
	for _, document := range t.documents {
		for _, node := range document.nodes {
			for _, relation := range node.Relations {
				other := t.Find(node.Path, relation.Target)
				if other == nil || !relation.inTree() {
					continue
				}
				child, parent := node, other
				if relation.Kind == "Child" {
					child, parent = other, node
				}
				t.parents[child] = append(t.parents[child], parent)
				t.children[parent] = append(t.children[parent], child)
			}
		}
	}
}

func (t *Tree) readMarkers() error {
	hits, err := t.snapshot.Word("@relation")
	if err != nil {
		return err
	}
	for _, hit := range hits {
		if slices.ContainsFunc(prose, func(ending string) bool { return strings.HasSuffix(hit.Path, ending) }) {
			continue
		}
		for _, marker := range markersIn(characters.First(hit.Text, maxLine)) {
			marker.Path, marker.Line = hit.Path, hit.Line
			t.markers = append(t.markers, marker)
			for _, uid := range marker.UIDs {
				t.places[uid] = append(t.places[uid], marker)
				if node := t.Find(marker.Path, uid); node != nil {
					t.named[node] = append(t.named[node], marker)
				}
			}
		}
	}
	return nil
}

// markersIn a line have at most 500 characters between their brackets, and no other brackets. Without "scope=" it is no marker
// of StrictDoc.
func markersIn(line string) []*Marker {
	var found []*Marker
	for {
		_, rest, ok := strings.Cut(line, "@relation(")
		if !ok {
			return found
		}
		line = rest
		end := strings.IndexAny(rest, "()")
		if end < 1 || rest[end] == '(' || characters.First(rest[:end], 500) != rest[:end] {
			continue
		}
		inside := strings.Clone(rest[:end]) // the line can be a long one
		line = rest[end:]
		marker, parts := &Marker{Scope: scopeIn(inside)}, strings.Split(inside, ",")
		for _, part := range parts {
			if part = characters.Strip(part); part != "" && !strings.Contains(part, "=") {
				marker.UIDs = append(marker.UIDs, part)
			}
		}
		if len(marker.UIDs) < len(parts) {
			found = append(found, marker)
		}
	}
}

// scopeIn the brackets of a marker is the word after "scope =".
func scopeIn(inside string) string {
	for from := 0; ; {
		at := strings.Index(inside[from:], "scope")
		if at < 0 {
			return ""
		}
		at += from
		from = at + len("scope")
		if before := []rune(inside[:at]); len(before) > 0 && characters.IsWord(before[len(before)-1]) {
			continue
		}
		rest, ok := strings.CutPrefix(characters.StripLeft(inside[from:]), "=")
		if !ok {
			continue
		}
		rest = characters.StripLeft(rest)
		end := strings.IndexFunc(rest, func(one rune) bool { return !characters.IsWord(one) })
		if end < 0 {
			end = len(rest)
		}
		if end > 0 {
			return rest[:end]
		}
	}
}

// Project of a file, see Projects.
func (t *Tree) Project(path string) string { return t.projects.Of(path) }

// Find a requirement by the UID or MID that a file names. nil: there is none.
func (t *Tree) Find(path, name string) *Node {
	key := place{t.Project(path), name}
	if node := t.nodes[key]; node != nil {
		return node
	}
	return t.mids[key]
}

// Each gives files of this commit, without those that are larger.
func (t *Tree) Each(paths []string, largest int, do func(path string, data []byte)) error {
	tree, err := t.snapshot.Tree()
	if err != nil {
		return err
	}
	return t.snapshot.Each(slices.DeleteFunc(slices.Clone(paths), func(path string) bool { return tree[path].Size > largest }), do)
}

// Requirements in the order of the documents.
func (t *Tree) Requirements() []*Node { return t.requirements }

// Markers in the code, in the order of git.
func (t *Tree) Markers() []*Marker { return t.markers }

// NamedBy gives the places in the code of the same project that name a requirement.
func (t *Tree) NamedBy(node *Node) []*Marker { return t.named[node] }

// Same gives a requirement of another tree in this one, also if only one of them has its present UID. nil: it is not here.
func (t *Tree) Same(node *Node, other *Tree) *Node {
	if node.MID != "" {
		if found := t.Find(node.Path, node.MID); found != nil {
			return found
		}
	}
	if found := t.Find(node.Path, node.UID); found != nil || node.Title == "" {
		return found
	}
	// Without an MID, a new UID can only be recognised by the title.
	gone, known := t.titles[other]
	if !known {
		gone = map[place]*Node{}
		for _, old := range t.requirements {
			key := place{t.Project(old.Path), old.Title}
			if gone[key] == nil && other.Find(old.Path, old.UID) == nil {
				gone[key] = old
			}
		}
		t.titles[other] = gone
	}
	return gone[place{other.Project(node.Path), node.Title}]
}

// isElsewhere says whether a UID stands in a file that is not read here, such as Markdown, a comment or an excluded document.
func (t *Tree) isElsewhere(uid string) (bool, error) {
	if t.elsewhere == nil {
		hits, err := t.snapshot.Word("UID")
		if err != nil {
			return false, err
		}
		t.elsewhere = map[string]bool{}
		for _, hit := range hits {
			for _, one := range given([]rune(characters.First(hit.Text, maxLine))) {
				t.elsewhere[one] = true
			}
		}
	}
	return t.elsewhere[uid], nil
}

func inUID(one rune) bool { return characters.IsWord(one) || strings.ContainsRune(".:/-", one) }

// given are the names that follow the word UID in a line, with up to six other characters between them.
func given(line []rune) []string {
	var found []string
	for i := 0; i+3 < len(line); i++ {
		if line[i] != 'U' || line[i+1] != 'I' || line[i+2] != 'D' || i > 0 && characters.IsWord(line[i-1]) {
			continue
		}
		gap := 0
		for gap < 6 && i+3+gap < len(line) && !characters.IsWord(line[i+3+gap]) {
			gap++
		}
		for ; gap > 0; gap-- { // signs such as a colon can belong to both
			if start := i + 3 + gap; start < len(line) && inUID(line[start]) {
				end := start
				for end < len(line) && inUID(line[end]) {
					end++
				}
				found = append(found, string(line[start:end]))
				i = end - 1
				break
			}
		}
	}
	return found
}

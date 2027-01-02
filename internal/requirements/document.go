package requirements

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

// maxName is the number of characters of a UID that count. The name of a requirement stands in every message about it, so a
// huge one in a small document could fill the memory.
const maxName = 1000

var (
	header = regexp.MustCompile(`\A\[{1,2}(/?[A-Z][A-Z0-9_]*)\]{1,2}\z`)
	field  = regexp.MustCompile(`\A([A-Z][A-Z0-9_-]*(?: [A-Z0-9_-]+)*):(?: (.*))?\z`)
	item   = regexp.MustCompile(`\A(?:- |  )([A-Z]+): (.+)\z`)
	// Blocks that hold no requirement.
	noRequirement = map[string]bool{"DOCUMENT": true, "GRAMMAR": true, "DOCUMENT_FROM_FILE": true, "SECTION": true, "TEXT": true}
)

// Relation of a requirement to another one or to a file.
type Relation struct {
	Kind   string // "Parent", "Child", "File" or a type of the project
	Target string
	Line   int
}

func (r Relation) inTree() bool { return r.Kind == "Parent" || r.Kind == "Child" }

// Node is a requirement, or another node of the grammar that can have relations.
type Node struct {
	Path                    string
	Line                    int
	Kind                    string
	UID, MID, Title, Status string
	LastLine                int
	Relations               []Relation
}

func (n *Node) place() string { return at(n.Path, n.Line) }

func at(path string, line int) string { return snapshot.Shown(path) + ":" + strconv.Itoa(line) }

// label of the requirement. The report shows it in a block of code.
func (n *Node) label() string {
	text := n.UID
	if n.Title != "" {
		text += ` "` + characters.First(n.Title, 120) + `"`
	}
	return strings.ReplaceAll(text, "`", "'")
}

// read the nodes of one document, and the first line that cannot be read, or 0.
func read(path string, data []byte) (nodes []*Node, wrong int) {
	var node *Node
	lines := snapshot.SplitLines(data)
	inText := false   // inside a [FREETEXT], which older documents have
	block := 0        // line where a text of several lines begins
	inFields := false // in the list of the relations
	for i, line := range lines {
		number := i + 1
		if block > 0 {
			if characters.StripRight(line) == "<<<" {
				block = 0
			}
			continue
		}
		if inText {
			inText = characters.Strip(line) != "[/FREETEXT]"
			continue
		}
		if strings.HasPrefix(line, "[") {
			if match := header.FindStringSubmatch(characters.Strip(line)); match != nil {
				inText, node, inFields = match[1] == "FREETEXT", nil, false
				if !inText && !strings.HasPrefix(match[1], "/") {
					node = &Node{Path: path, Line: number, Kind: strings.Clone(match[1])}
					nodes = append(nodes, node)
				}
				continue
			}
		}
		text := characters.StripRight(line)
		if text == "" || strings.HasPrefix(line, " ") && !inFields {
			continue
		}
		if inFields {
			if match := item.FindStringSubmatch(text); match != nil {
				if node != nil {
					node.add(match[1], characters.Strip(match[2]), number)
				}
				continue
			}
		}
		if match := field.FindStringSubmatch(text); match != nil {
			value := characters.Strip(match[2])
			inFields = match[1] == "RELATIONS" || match[1] == "REFS"
			if value == ">>>" {
				block = number
			} else if node != nil {
				node.set(match[1], value)
			}
		} else if wrong == 0 && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "-") {
			wrong = number
		}
	}
	for i, one := range nodes {
		one.LastLine = len(lines)
		if i+1 < len(nodes) {
			one.LastLine = nodes[i+1].Line - 1
		}
		for characters.Strip(lines[one.LastLine-1]) == "" {
			one.LastLine--
		}
	}
	if wrong == 0 {
		wrong = block // a text without an end
	}
	return nodes, wrong
}

// The values are copied, so that they do not keep the whole document in memory.

func (n *Node) set(name, value string) {
	switch name {
	case "UID":
		n.UID = strings.Clone(characters.First(value, maxName))
	case "MID":
		n.MID = strings.Clone(characters.First(value, maxName))
	case "TITLE":
		n.Title = strings.Clone(value)
	case "STATUS":
		n.Status = strings.Clone(value)
	}
}

func (n *Node) add(name, value string, line int) {
	value = strings.Clone(characters.First(value, maxName))
	if name == "TYPE" {
		n.Relations = append(n.Relations, Relation{value, "", line})
	} else if last := len(n.Relations) - 1; name == "VALUE" && last >= 0 {
		n.Relations[last].Target, n.Relations[last].Line = value, line
	}
}

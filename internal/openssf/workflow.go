package openssf

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
)

const (
	maxWorkflow = 200_000 // bytes
	maxName     = 300     // characters of the name of an action
	maxNested   = 1000    // lists and mappings inside of each other
)

var errWorkflow = errors.New("no workflow that can be read")

// parse a file with one document. nil without an error: it is empty.
func parse(data []byte) (*yaml.Node, error) {
	root, err := parseOnce(data)
	if err != nil && bytes.IndexByte(data, '?') >= 0 && !bytes.Contains(data, []byte(stand)) {
		// Other readers allow a question mark inside of a word also between brackets, as in {uses: a?b}, the library does not.
		if root, err = parseOnce(withStands(data)); err == nil {
			restore(root)
		}
	}
	return root, err
}

// stand is a character without a meaning that stands for a question mark in the meantime.
const stand = "\uE000"

// withStands replaces the question marks inside of words, but not those that begin a key.
func withStands(data []byte) []byte {
	var out bytes.Buffer
	for i, one := range data {
		if one == '?' && i > 0 && bytes.IndexByte([]byte(" \t\r\n,[{"), data[i-1]) < 0 {
			out.WriteString(stand)
		} else {
			out.WriteByte(one)
		}
	}
	return out.Bytes()
}

func restore(root *yaml.Node) {
	open := []*yaml.Node{root}
	for len(open) > 0 {
		node := open[len(open)-1]
		open = append(open[:len(open)-1], node.Content...)
		node.Value = strings.ReplaceAll(node.Value, stand, "?")
	}
}

func parseOnce(data []byte) (*yaml.Node, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var document, second yaml.Node
	if err := decoder.Decode(&document); errors.Is(err, io.EOF) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if err := decoder.Decode(&second); !errors.Is(err, io.EOF) || len(document.Content) != 1 {
		return nil, errWorkflow
	}
	return document.Content[0], check(document.Content[0])
}

// check what other readers of YAML refuse: a name for two anchors, and too many levels.
func check(root *yaml.Node) error {
	anchors := map[string]bool{}
	level := []*yaml.Node{root}
	for depth := 0; len(level) > 0; depth++ {
		var next []*yaml.Node
		for _, node := range level {
			if node.Kind != yaml.AliasNode && node.Anchor != "" {
				if anchors[node.Anchor] {
					return errWorkflow
				}
				anchors[node.Anchor] = true
			}
			if node.Kind != yaml.ScalarNode && node.Kind != yaml.AliasNode && depth >= maxNested {
				return errWorkflow
			}
			next = append(next, node.Content...)
		}
		level = next
	}
	return nil
}

func resolved(node *yaml.Node) *yaml.Node {
	if node != nil && node.Kind == yaml.AliasNode {
		return node.Alias
	}
	return node
}

func get(node *yaml.Node, name string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if key := resolved(node.Content[i]); key.Kind == yaml.ScalarNode && key.Value == name {
			return resolved(node.Content[i+1])
		}
	}
	return nil
}

func word(node *yaml.Node) string {
	if node != nil && node.Kind == yaml.ScalarNode {
		return node.Value
	}
	return ""
}

// every gives the nodes of a list, or the keys (from 0) or values (from 1) of a mapping.
func every(node *yaml.Node, from int) []*yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode && node.Kind != yaml.SequenceNode {
		return nil
	}
	step := 2
	if node.Kind == yaml.SequenceNode {
		from, step = 0, 1
	}
	var found []*yaml.Node
	for i := from; i < len(node.Content); i += step {
		found = append(found, resolved(node.Content[i]))
	}
	return found
}

// runs says whether a job or step is not switched off by "if: false".
func runs(node *yaml.Node) bool {
	text := strings.TrimPrefix(characters.Strip(word(get(node, "if"))), "${{")
	return characters.Lower(characters.Strip(strings.TrimSuffix(text, "}}"))) != "false"
}

func withoutComments(text string) string {
	return strings.Join(slices.DeleteFunc(strings.Split(text, "\n"), func(line string) bool {
		return strings.HasPrefix(characters.StripLeft(line), "#")
	}), "\n")
}

// commands are what a workflow or an action runs. alone: it also starts without a person.
func commands(data []byte) (text string, alone bool) {
	root, err := parse(data)
	if err != nil {
		return "", false
	}
	events := get(root, "on")
	names := every(events, 0)
	if len(names) == 0 && (events == nil || events.Kind != yaml.MappingNode) {
		names = []*yaml.Node{events}
	}
	alone = len(names) == 0
	for _, event := range names {
		alone = alone || word(event) != "workflow_dispatch"
	}
	var found []string
	seen := map[*yaml.Node]bool{nil: true} // aliases can name the same job, step or script thousands of times
	isNew := func(node *yaml.Node) bool {
		known := seen[node]
		seen[node] = true
		return !known
	}
	add := func(text string) {
		if text != "" {
			found = append(found, text)
		}
	}
	step := func(node *yaml.Node) {
		if uses := get(node, "uses"); uses != nil {
			text := characters.First(word(uses), maxName)
			if characters.Lower(word(get(get(node, "with"), "attestations"))) == "false" {
				text += " without attestations"
			}
			add(text)
		}
		if run := get(node, "run"); isNew(run) {
			add(withoutComments(word(run)))
		}
	}
	jobs := every(get(root, "jobs"), 1)
	if action := get(root, "runs"); action != nil {
		jobs = append(jobs, action)
	}
	for _, job := range jobs {
		if !isNew(job) || !runs(job) {
			continue
		}
		var steps []*yaml.Node
		if all := get(job, "steps"); isNew(all) {
			steps = every(all, 1)
		}
		step(job)
		for _, one := range steps {
			if isNew(one) && runs(one) {
				step(one)
			}
		}
	}
	return strings.Join(found, "\n"), alone
}

package requirements

import (
	"fmt"
	"slices"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

const (
	// MaxShown is the number of changed requirements with their tree, and of markers with their size.
	MaxShown  = 30
	maxOpen   = 100 // requirements that are not finished and that no changed code names
	maxPlaces = 8
	maxDepth  = 6
)

// Reported marks a line for the model about which there is a message already.
const Reported = " [reported by the fixed check]"

func first[T any](all []T, most int) []T { return all[:min(len(all), most)] }

// status of every requirement that the change touches, and the open ones that it could implement.
//
// @relation(REV-133, scope=function)
func (c *comparison) status(nodes []*Node, reported map[*Node]bool, names *config.StatusNames) []string {
	state := func(node *Node) string {
		if reported[node] {
			return Reported
		}
		return ""
	}
	var touched, waiting []*Node
	known := map[*Node]bool{}
	for _, node := range nodes {
		if !known[node] {
			known[node] = true
			touched = append(touched, node)
		}
	}
	for _, node := range c.after.requirements {
		if stage := names.Stage(node.Status); !known[node] && (stage == "proposed" || stage == "agreed") {
			waiting = append(waiting, node)
		}
	}
	var lines []string
	for _, node := range first(touched, MaxShown) {
		was := ""
		if old := c.before.Same(node, c.after); old != nil && old.Status != node.Status {
			was = fmt.Sprintf(" (before the change: %s)", statusOf(old))
		}
		markers := c.after.NamedBy(node)
		var places []string
		for _, marker := range first(markers, maxPlaces) {
			places = append(places, at(marker.Path, marker.Line))
		}
		more := ""
		if len(markers) > maxPlaces {
			more = fmt.Sprintf(" and %d more", len(markers)-maxPlaces)
		} else if len(markers) == 0 {
			places = []string{"none"}
		}
		lines = append(lines, fmt.Sprintf("%s (%s): %s%s, code: %s%s%s", node.label(), node.place(), statusOf(node), was, strings.Join(places, ", "), more, state(node)))
	}
	if len(touched) > MaxShown {
		lines = append(lines, fmt.Sprintf("%d more requirements that the change touches", len(touched)-MaxShown))
	}
	if len(waiting) > 0 {
		lines = append(lines, "Not finished yet, and not named by the changed code:")
	}
	for _, node := range first(waiting, maxOpen) {
		lines = append(lines, fmt.Sprintf("%s (%s): %s%s", node.label(), node.place(), statusOf(node), state(node)))
	}
	if len(waiting) > maxOpen {
		lines = append(lines, fmt.Sprintf("%d more", len(waiting)-maxOpen))
	}
	if len(lines) == 0 {
		return nil
	}
	return append(names.Lines(), lines...)
}

func statusOf(node *Node) string {
	if node.Status == "" {
		return "no status"
	}
	return strings.ReplaceAll(characters.First(node.Status, 40), "`", "'")
}

// show the tree around every requirement that the change touches.
func (c *comparison) show(linked []link) []string {
	changed := c.changed()
	var lines []string
	shown := map[*Node]bool{}
	for _, node := range first(changed, MaxShown) {
		shown[node] = true
		state := "new"
		if c.before.Find(node.Path, node.UID) != nil {
			state = "changed"
		}
		lines = append(lines, fmt.Sprintf("%s (%s, %s)", node.label(), state, node.place()))
		lines = append(lines, c.after.around(node)...)
	}
	if len(changed) > MaxShown {
		lines = append(lines, fmt.Sprintf("%d more changed requirements", len(changed)-MaxShown))
	}
	removed := 0
	for _, node := range c.before.requirements {
		if c.after.Find(node.Path, node.UID) != nil {
			continue
		}
		if removed++; removed > MaxShown {
			break
		}
		lines = append(lines, fmt.Sprintf("%s (removed, was in %s)", node.label(), snapshot.Shown(node.Path)))
		for _, child := range first(c.before.children[node], maxPlaces) {
			lines = append(lines, "  child before: "+child.label())
		}
		lines = append(lines, c.after.codeOf(node)...)
	}
	named := slices.DeleteFunc(nodesOf(linked, c.after), func(node *Node) bool { return shown[node] })
	for _, node := range first(named, MaxShown) {
		lines = append(lines, fmt.Sprintf("%s (named by changed code, %s)", node.label(), node.place()))
	}
	return lines
}

func (t *Tree) codeOf(node *Node) (lines []string) {
	for _, marker := range first(t.places[node.UID], maxPlaces) {
		lines = append(lines, "  code: "+at(marker.Path, marker.Line))
	}
	return lines
}

// around a requirement: those above it, its children and its code.
func (t *Tree) around(node *Node) []string {
	var lines []string
	way, seen, word := []*Node{node}, map[*Node]bool{node: true}, "parent"
	for depth := 0; len(way) > 0 && depth < maxDepth; depth++ {
		var above []*Node
		for _, below := range way {
			for _, parent := range t.parents[below] {
				if !seen[parent] {
					seen[parent] = true
					above = append(above, parent)
				}
			}
		}
		way = first(above, maxPlaces)
		for _, parent := range way {
			lines = append(lines, fmt.Sprintf("  %s: %s (%s)", word, parent.label(), parent.place()))
		}
		word = "above"
	}
	if len(t.parents[node]) == 0 {
		lines = append(lines, "  parent: none")
	}
	children, places := t.children[node], t.places[node.UID]
	for _, child := range first(children, maxPlaces) {
		lines = append(lines, fmt.Sprintf("  child: %s (%s)", child.label(), child.place()))
	}
	lines = append(lines, t.codeOf(node)...)
	if len(children) > maxPlaces {
		lines = append(lines, fmt.Sprintf("  %d more children", len(children)-maxPlaces))
	}
	if len(places) > maxPlaces {
		lines = append(lines, fmt.Sprintf("  %d more places in the code", len(places)-maxPlaces))
	}
	return lines
}

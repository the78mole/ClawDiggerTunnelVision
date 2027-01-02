package kicad

import (
	"fmt"
	"slices"
	"strings"
)

const maxPins = 40 // of one net

// net is what is connected.
type net struct {
	names  map[string]bool
	pins   ordered[string] // fixed ID of a pin, and how it is shown
	closed bool            // has a mark for "not connected"
	called string          // see title
}

func (n *net) name(text string) {
	if n.names == nil {
		n.names = map[string]bool{}
	}
	n.names[text] = true
}

func (n *net) title() string {
	if n.called == "" {
		var found []string
		for name := range n.names {
			found = append(found, short(name))
		}
		slices.Sort(found)
		if n.called = strings.Join(found, "/"); n.called == "" {
			n.called = "without a name"
		}
	}
	return n.called
}

func (n *net) sameNames(other *net) bool {
	if len(n.names) != len(other.names) {
		return false
	}
	for name := range n.names {
		if !other.names[name] {
			return false
		}
	}
	return true
}

// missing gives the first pins that the other net does not have.
func (n *net) missing(other *net, costs *budget) []string {
	var found []string
	for pin, shown := range n.pins.all() {
		if len(found) == maxPins {
			break
		}
		costs.work(len(pin))
		if other == nil || other.pins.place(pin) < 0 {
			found = append(found, shown)
		}
	}
	return found
}

// compareNets gives the nets with other pins or names, and those of the touched parts. The ID of a pin begins with that of its part.
func compareNets(before, after []*net, touched map[string]bool, costs *budget) ([]string, error) {
	of := map[string]int{}
	for number, one := range before {
		for _, pin := range one.pins.keys {
			of[pin] = number
		}
	}
	var lines []string
	for _, now := range after {
		if now.pins.len() == 0 {
			continue
		}
		if line := now.change(mostOf(now, before, of), touched, costs); line != "" {
			costs.keep(len(line))
			lines = append(lines, line)
		}
		if costs.over() {
			return nil, tooMuch()
		}
	}
	slices.Sort(lines)
	return limit(lines, "nets"), nil
}

// mostOf is the earlier net with the most pins of this one. With equal numbers, the pin that comes first decides.
func mostOf(now *net, before []*net, of map[string]int) *net {
	shared, order := map[int]int{}, []int{}
	for _, pin := range now.pins.keys {
		if number, existed := of[pin]; existed {
			if shared[number] == 0 {
				order = append(order, number)
			}
			shared[number]++
		}
	}
	if len(order) == 0 {
		return nil
	}
	best := order[0]
	for _, number := range order {
		if shared[number] > shared[best] {
			best = number
		}
	}
	return before[best]
}

// change is empty if there is none since then, which can be nil.
func (n *net) change(then *net, touched map[string]bool, costs *budget) string {
	came, renamed, closed := n.missing(then, costs), false, false
	var gone []string
	if then != nil {
		gone, renamed, closed = then.missing(n, costs), !then.sameNames(n), then.closed != n.closed
	}
	if len(came) == 0 && len(gone) == 0 && !renamed && !closed && !slices.ContainsFunc(n.pins.keys, func(pin string) bool {
		part, _, _ := strings.Cut(pin, " ")
		return touched[part]
	}) {
		return ""
	}
	pins := n.pins.values
	text := n.title() + ": " + strings.Join(pins[:min(len(pins), maxPins)], ", ")
	if len(pins) > maxPins {
		text += fmt.Sprintf(" and %d more", len(pins)-maxPins)
	}
	if len(pins) == 1 && len(n.names) == 0 {
		text = pins[0] + " is connected to nothing"
		if n.closed {
			text += ", marked as intended"
		}
	}
	if then == nil {
		return text + " [new]"
	}
	if len(came) > 0 {
		text += " [new here: " + strings.Join(came, ", ") + "]"
	}
	if len(gone) > 0 {
		text += " [no longer here: " + strings.Join(gone, ", ") + "]"
	}
	if renamed {
		text += " [was " + then.title() + "]"
	}
	if closed && !n.closed {
		text += " [mark for not connected removed]"
	}
	return text
}

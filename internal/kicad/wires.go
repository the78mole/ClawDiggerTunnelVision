package kicad

import (
	"cmp"
	"math"
	"math/big"
	"slices"
)

// point in units of 0.1 µm. Both are whole numbers, also those that are too large for an int.
type point struct{ x, y float64 }

func pointAt(x, y float64) (point, error) {
	found := point{math.RoundToEven(x * 10000), math.RoundToEven(y * 10000)}
	if !finite(found.x) || !finite(found.y) {
		return point{}, unexpected()
	}
	return found, nil
}

// placeOf an element, from its list "at".
func placeOf(n node) (point, error) {
	at := n.numbersOf("at", 2)
	return pointAt(at[0], at[1])
}

// groups of points that belong together.
type groups struct {
	number map[point]int
	parent []int
}

func (g *groups) find(p point) int {
	number, known := g.number[p]
	if !known {
		number = len(g.parent)
		g.number[p], g.parent = number, append(g.parent, number)
	}
	for g.parent[number] != number {
		g.parent[number] = g.parent[g.parent[number]]
		number = g.parent[number]
	}
	return number
}

func (g *groups) join(one, other point) { g.parent[g.find(one)] = g.find(other) }

// wire is a straight piece between two points.
type wire struct{ start, end point }

// wiresOf a schematic. The ends of each are joined.
func wiresOf(root node, g *groups) ([]wire, error) {
	var wires []wire
	for one := range root.all("wire") {
		pairs, err := pointsOf(one)
		if err != nil {
			return nil, err
		}
		for i := range pairs {
			if pairs[i], err = pointAt(pairs[i].x, pairs[i].y); err != nil {
				return nil, err
			}
			if i > 0 {
				wires = append(wires, wire{pairs[i-1], pairs[i]})
				g.join(pairs[i-1], pairs[i])
			}
		}
	}
	return wires, nil
}

// pointsOf a list, as they are in the file. They can be infinite or no numbers.
func pointsOf(n node) ([]point, error) {
	var found []point
	for one := range n.get("pts").all("xy") {
		x, ok := number(one.textAt(1))
		y, also := number(one.textAt(2))
		if !ok || !also {
			return nil, &fault{one.line(), "not a point"}
		}
		found = append(found, point{x, y})
	}
	return found, nil
}

// attach each point to all wires on which it lies.
func attach(points []point, wires []wire, g *groups, costs *budget) error {
	slices.SortFunc(points, func(a, b point) int { return cmp.Or(cmp.Compare(a.x, b.x), cmp.Compare(a.y, b.y)) })
	points = slices.Compact(points)
	// Nearly all wires are parallel to an axis. They are sorted by their line, so that a large sheet needs no time.
	flat, upright, others := map[float64][]span{}, map[float64][]span{}, []wire{}
	for _, one := range wires {
		a, b := one.start, one.end
		switch {
		case a.y == b.y:
			flat[a.y] = append(flat[a.y], span{min(a.x, b.x), max(a.x, b.x), a})
		case a.x == b.x:
			upright[a.x] = append(upright[a.x], span{min(a.y, b.y), max(a.y, b.y), a})
		default:
			others = append(others, one)
		}
	}
	rows, columns := map[float64][]point{}, map[float64][]point{}
	for _, p := range points {
		rows[p.y], columns[p.x] = append(rows[p.y], p), append(columns[p.x], p)
	}
	for y, spans := range flat {
		sweep(rows[y], spans, func(p point) float64 { return p.x }, g)
	}
	for x, spans := range upright {
		sweep(columns[x], spans, func(p point) float64 { return p.y }, g)
	}
	if costs.work(2 * len(points) * len(others)); costs.over() {
		return tooMuch()
	}
	for _, p := range points {
		for _, one := range others {
			if one.touches(p, costs) {
				g.join(p, one.start)
			}
		}
		if costs.over() {
			return tooMuch()
		}
	}
	return nil
}

// span is a wire on a line, from low to high.
type span struct {
	low, high float64
	start     point
}

// sweep along one line. The points are sorted. What was once joined needs only one representative from then on.
func sweep(points []point, spans []span, position func(point) float64, g *groups) {
	slices.SortFunc(spans, func(a, b span) int { return cmp.Compare(a.low, b.low) })
	reach := math.Inf(-1) // of the wires on which the point before lies
	for i, p := range points {
		at := position(p)
		if reach >= at {
			g.join(p, points[i-1])
		}
		for len(spans) > 0 && spans[0].low <= at {
			if spans[0].high >= at {
				g.join(p, spans[0].start)
				reach = max(reach, spans[0].high)
			}
			spans = spans[1:]
		}
	}
}

const (
	exact     = 1 << 30 // up to here the products fit into 64 bits
	bigEffort = 1000
)

// touches says whether the point lies on a wire that is not parallel to an axis.
func (w wire) touches(p point, costs *budget) bool {
	a, b := w.start, w.end
	if p.x < min(a.x, b.x) || p.x > max(a.x, b.x) || p.y < min(a.y, b.y) || p.y > max(a.y, b.y) {
		return false
	}
	if max(math.Abs(a.x), math.Abs(a.y), math.Abs(b.x), math.Abs(b.y)) < exact {
		return (int64(b.x)-int64(a.x))*(int64(p.y)-int64(a.y)) == (int64(b.y)-int64(a.y))*(int64(p.x)-int64(a.x))
	}
	costs.work(bigEffort)
	product := func(to, from, other, start float64) *big.Int {
		return new(big.Int).Mul(new(big.Int).Sub(whole(to), whole(from)), new(big.Int).Sub(whole(other), whole(start)))
	}
	return product(b.x, a.x, p.y, a.y).Cmp(product(b.y, a.y, p.x, a.x)) == 0
}

func whole(value float64) *big.Int {
	found, _ := big.NewFloat(value).Int(nil)
	return found
}

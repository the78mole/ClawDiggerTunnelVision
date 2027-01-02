package kicad

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
)

const maxPads = 10 // with the same number in one footprint

var (
	padShape = []string{"size", "drill", "layers", "rect_delta", "roundrect_rratio", "chamfer_ratio", "chamfer", "clearance", "zone_connect",
		"solder_mask_margin", "solder_paste_margin", "solder_paste_margin_ratio", "options", "primitives"}
	drawings     = []string{"fp_line", "fp_rect", "fp_circle", "fp_arc", "fp_poly", "fp_curve"}
	drawingShape = []string{"start", "mid", "end", "center", "pts", "layer", "width", "stroke", "fill"}
	trackShape   = []string{"start", "mid", "end", "width", "layer"}
	viaShape     = []string{"at", "size", "drill", "layers"}
)

// board is what counts on a board.
type board struct {
	version string
	parts   ordered[part]
	insides map[string]*inside // of the footprints, by the ID of the part
	nets    []*net
	copper  map[string]*copper // by net
	zones   ordered[part]
	fills   ordered[string]
	outline outline
	others  counter[element]
	counts  counter[element] // only their number is shown
}

type outline struct {
	edges counter[node]
	size  string
}

// inside has the pads of a footprint by their number, and its drawings.
type inside struct {
	pads     ordered[*counter[pad]]
	drawings counter[node]
}

type pad struct {
	what, place string
	shape       []node
}

// copper is the tracks and vias of one net.
type copper struct {
	lengths map[track]float64
	vias    map[hole]int
	places  counter[node]
}

type track struct{ width, layer string }

type hole struct{ size, drill string }

func (c *copper) String() string {
	var found []string
	for _, one := range slices.SortedFunc(maps.Keys(c.lengths), func(a, b track) int {
		return cmp.Or(strings.Compare(a.width, b.width), strings.Compare(a.layer, b.layer))
	}) {
		found = append(found, fmt.Sprintf("%s mm of %s mm on %s", fixed(c.lengths[one]), one.width, short(one.layer)))
	}
	for _, one := range slices.SortedFunc(maps.Keys(c.vias), func(a, b hole) int {
		return cmp.Or(strings.Compare(a.size, b.size), strings.Compare(a.drill, b.drill))
	}) {
		found = append(found, fmt.Sprintf("%d vias %s/%s", c.vias[one], one.size, one.drill))
	}
	if len(found) == 0 {
		return "no tracks"
	}
	return strings.Join(found, ", ")
}

// shaped gives the lists with these names, in the order of the names.
func shaped(n node, names []string) []node {
	found := slices.Collect(n.all(names...))
	slices.SortStableFunc(found, func(a, b node) int { return slices.Index(names, a.name()) - slices.Index(names, b.name()) })
	return found
}

// shapeKey does not depend on how the numbers are written.
func shapeKey(shape []node, before ...string) string {
	var out strings.Builder
	for _, text := range before {
		writeText(&out, text)
	}
	for _, one := range shape {
		one.write(&out, asNumber)
	}
	return out.String()
}

// insideOf a footprint. The places are those in the footprint, so that moving it changes nothing.
func insideOf(n node) *inside {
	found, turn := &inside{}, n.numbersOf("at", 3)[2]
	for one := range n.all("pad") {
		at := one.numbersOf("at", 3) // the angle contains that of the footprint
		var what []string
		for _, i := range []int{2, 3} {
			if text, ok := one.part(i).value(); ok {
				what = append(what, text)
			}
		}
		added := pad{strings.Join(what, " "), fmt.Sprintf("at %s %s, turned by %s", general(at[0]), general(at[1]), general(modulo(at[2]-turn, 360))),
			shaped(one, padShape)}
		number := one.first()
		if number == "" {
			number = "without a number"
		}
		pads := found.pads.at(number)
		if *pads == nil {
			*pads = &counter[pad]{}
		}
		(*pads).add(shapeKey(added.shape, added.what, added.place), added)
	}
	for one := range n.all(drawings...) {
		found.drawings.add(shapeKey(shaped(one, drawingShape), one.name()), one)
	}
	return found
}

// layers of drawings.
func layersOf(drawings ...*counter[node]) string {
	found := map[string]string{}
	for _, some := range drawings {
		for _, drawing := range some.all() {
			for layer := range drawing.value.all("layer") {
				if name := layer.part(1); name.exists() {
					text, ok := name.value()
					if text = asNumber(text); !ok {
						text = name.tuple()
					}
					found[name.key(asNumber)] = text
				}
			}
		}
	}
	return strings.Join(slices.Sorted(maps.Values(found)), ", ")
}

func (b *board) compareInsides(before *board) []string {
	var lines []string
	// Another version of KiCad writes the same drawing in another way.
	sameFormat := before.version == b.version
	if before.parts.len() > 0 && !sameFormat {
		lines = append(lines, "not compared because of the other version of the file format: drawings inside the footprints, "+
			"such as courtyards, cut-outs and silkscreen")
	}
	for key, one := range b.parts.all() {
		earlier, existed := before.parts.get(key)
		if !existed {
			continue
		}
		was, _ := earlier.properties.get("side")
		if is, _ := one.properties.get("side"); was != is {
			continue // everything is mirrored, and the change of the side is already listed
		}
		then, now := before.insides[key], b.insides[key]
		for _, name := range union(&then.pads, &now.pads) {
			old, _ := then.pads.get(name)
			fresh, _ := now.pads.get(name)
			if old == nil {
				old = &counter[pad]{}
			}
			if fresh == nil {
				fresh = &counter[pad]{}
			}
			if !old.equal(fresh) {
				lines = append(lines, fmt.Sprintf("%s (line %d) pad %s: %s", one.name, one.line, short(name), padsChanged(old.minus(fresh), fresh.minus(old))))
			}
		}
		if sameFormat && !then.drawings.equal(&now.drawings) {
			layers := layersOf(then.drawings.minus(&now.drawings), now.drawings.minus(&then.drawings))
			lines = append(lines, fmt.Sprintf("%s (line %d): other drawings on %s", one.name, one.line, short(layers)))
		}
	}
	return limit(lines, "footprints")
}

func (p pad) texts() []string {
	found := []string{p.what, p.place}
	for _, one := range p.shape {
		found = append(found, one.shape())
	}
	return found
}

// padsChanged shows the pads with one number that differ. Of a single one only what differs, so that nothing hides it.
func padsChanged(before, after *counter[pad]) string {
	then, was := firstPads(before)
	now, is := firstPads(after)
	if was == 1 && is == 1 {
		then[0], now[0] = without(then[0], now[0]), without(now[0], then[0])
	}
	one, other := listed(then, was), listed(now, is)
	if one == other {
		return one + " -> other values, too long to show"
	}
	return one + " -> " + other
}

func firstPads(pads *counter[pad]) (found [][]string, count int) {
	for _, one := range pads.all() {
		for i := 0; i < one.count && len(found) < maxPads; i++ {
			found = append(found, one.value.texts())
		}
		count += one.count
	}
	return found, count
}

func without(texts, others []string) []string {
	known := map[string]bool{}
	for _, text := range others {
		known[text] = true
	}
	return slices.DeleteFunc(slices.Clone(texts), func(text string) bool { return known[text] })
}

func listed(pads [][]string, count int) string {
	var found []string
	for _, one := range pads {
		var texts []string
		for _, text := range one {
			texts = append(texts, short(text))
		}
		found = append(found, cmp.Or(strings.Join(texts, " "), "nothing"))
	}
	text := cmp.Or(strings.Join(found, "; "), "none")
	if count > maxPads {
		text += fmt.Sprintf("; and %d more", count-maxPads)
	}
	return text
}

// netNames by their number, until KiCad 9.
type netNames map[string]string

// of an element. Until KiCad 9 it has a number, with the name only at pads. Later it has the name.
func (names netNames) of(n node, costs *budget) string {
	found, count := "", 0
	for one := range n.get("net").parts() {
		found, _ = one.value()
		count++
	}
	if count < 2 {
		return ""
	}
	if count == 2 {
		if name, known := names[found]; known {
			found = name
		}
	}
	costs.work(len(found))
	return found
}

func boardOf(root node, costs *budget) (*board, error) {
	b, names := &board{version: root.textOf("version", ""), insides: map[string]*inside{}, copper: map[string]*copper{}}, netNames{}
	for one := range root.all("net") {
		number, numbered := one.part(1).value()
		if name, ok := one.part(2).value(); ok && numbered {
			names[number] = name
		}
	}
	if err := b.footprints(root, names, costs); err != nil {
		return nil, err
	}
	if err := b.tracks(root, names, costs); err != nil {
		return nil, err
	}
	number := 0
	for one := range root.all("zone") {
		b.zone(one, one.id(fmt.Sprintf("zone %d", number)), names, costs)
		if number++; costs.over() {
			return nil, tooMuch()
		}
	}
	return b, b.rest(root)
}

func (b *board) footprints(root node, names netNames, costs *budget) error {
	nets, number := map[string]*net{}, 0
	for one := range root.all("footprint", "module") {
		fields, key := properties(one), one.id(fmt.Sprintf("footprint %d", number))
		number++
		reference, ok := fields.get("Reference")
		if reference = short(reference); !ok {
			reference = "?"
		}
		fields.set("Footprint", one.first())
		fields.set("side", one.textOf("layer", ""))
		fields.set("attributes", strings.Join(slices.Sorted(one.get("attr").texts()), " "))
		fields = fields.only(func(name, value string) bool {
			return value != "" && name != "Reference" && name != "Sheetfile" && name != "Sheetname"
		})
		b.parts.set(key, part{one.line(), reference, fields, one.get("at").key(asWritten)})
		b.insides[key] = insideOf(one)
		for pad := range one.all("pad") {
			b.connect(pad, nets, key, reference, names.of(pad, costs), costs)
			if costs.over() {
				return tooMuch()
			}
		}
	}
	return nil
}

func (b *board) connect(pad node, nets map[string]*net, key, reference, name string, costs *budget) {
	called := pad.first()
	if called == "" { // holes for screws and paste
		return
	}
	kind := pad.textOf("pintype", "")
	var words []string
	for _, word := range []string{pad.textOf("pinfunction", ""), kind} {
		if word != "" && word != "~" && word != "passive" {
			words = append(words, short(word))
		}
	}
	id, shown := key+" "+called, reference+"."+short(called)
	if len(words) > 0 {
		shown += " (" + strings.Join(words, ", ") + ")"
	}
	costs.keep(perPin + len(id) + len(shown))
	title := cmp.Or(name, id)
	if nets[title] == nil {
		nets[title] = &net{}
		if name != "" {
			nets[title].name(name)
		}
		b.nets = append(b.nets, nets[title])
	}
	nets[title].pins.set(id, shown)
	nets[title].closed = nets[title].closed || strings.Contains(kind, "no_connect")
}

func (b *board) tracks(root node, names netNames, costs *budget) error {
	of := func(n node) *copper {
		name := names.of(n, costs)
		if b.copper[name] == nil {
			b.copper[name] = &copper{lengths: map[track]float64{}, vias: map[hole]int{}}
		}
		return b.copper[name]
	}
	for one := range root.all("segment", "arc") {
		start, end := one.numbersOf("start", 0), one.numbersOf("end", 0)
		if len(start) == 2 && len(end) == 2 {
			net := of(one)
			net.lengths[track{one.textOf("width", ""), one.textOf("layer", "")}] += distance(start[0]-end[0], start[1]-end[1])
			net.places.add(shapeKey(shaped(one, trackShape)), one)
		}
		if costs.over() {
			return tooMuch()
		}
	}
	for one := range root.all("via") {
		net := of(one)
		net.vias[hole{one.textOf("size", ""), one.textOf("drill", "")}]++
		net.places.add(shapeKey(shaped(one, viaShape)), one)
		if costs.over() {
			return tooMuch()
		}
	}
	return nil
}

func (b *board) zone(n node, key string, names netNames, costs *budget) {
	area, layers := n.get("keepout"), n.get("layers")
	if !layers.exists() {
		layers = n.get("layer")
	}
	title := "keep-out area"
	if !area.exists() {
		title = "zone " + short(cmp.Or(n.textOf("net_name", ""), names.of(n, costs), "without a net"))
	}
	var fields ordered[string]
	for _, one := range [][2]string{
		{"layers", strings.Join(slices.Collect(layers.texts()), " ")}, {"name", n.textOf("name", "")}, {"priority", n.textOf("priority", "")},
		{"min. thickness", n.textOf("min_thickness", "")}, {"pads", n.get("connect_pads").plain()}, {"fill", n.get("fill").plain()}, {"keep-out", area.plain()},
	} {
		if one[1] != "" {
			fields.set(one[0], one[1])
		}
	}
	together := func(names ...string) string {
		var out strings.Builder
		for one := range n.all(names...) {
			one.write(&out, asWritten)
		}
		return out.String()
	}
	b.zones.set(key, part{n.line(), title, fields, together("polygon")})
	if !area.exists() {
		b.fills.set(key, together("filled_polygon", "fill_segments"))
	}
}

// rest of the board: its outline, its settings, and what is only counted.
func (b *board) rest(root node) error {
	var box []point
	for one := range root.lists() {
		name := one.name()
		switch {
		case strings.HasPrefix(name, "gr_") && one.textOf("layer", "") == "Edge.Cuts":
			b.outline.edges.add(withoutID(one), one)
			for _, corner := range []string{"start", "mid", "end"} {
				if at := one.numbersOf(corner, 0); len(at) == 2 {
					box = append(box, point{at[0], at[1]})
				}
			}
			points, err := pointsOf(one)
			if err != nil {
				return err
			}
			box = append(box, points...)
		case slices.Contains([]string{"setup", "general", "layers", "title_block"}, name):
			for setting := range one.lists() {
				other := element{name, setting}
				b.others.add(other.key(), other)
			}
		case slices.Contains([]string{"gr_text", "net_class", "dimension"}, name):
			other := element{name, one}
			b.others.add(other.key(), other)
		case !slices.Contains([]string{"net", "footprint", "module", "segment", "arc", "via", "zone", "version", "generator", "generator_version", "paper",
			"embedded_fonts"}, name):
			other := element{name, one}
			b.counts.add(other.key(), other)
		}
	}
	if len(box) > 0 {
		b.outline.size = sizeOf(box)
	}
	return nil
}

// withoutID gives the key of a list that is the same when only its ID changes.
func withoutID(n node) string {
	var out strings.Builder
	for one := range n.parts() {
		if name := one.name(); one.isList() && (name == "uuid" || name == "tstamp") {
			continue
		}
		one.write(&out, asWritten)
	}
	return out.String()
}

// sizeOf the box around the points. A file can also have infinite ones, and some that are no numbers.
func sizeOf(points []point) string {
	low, high := points[0], points[0]
	for _, one := range points[1:] {
		// Not min and max, which make everything else no number, too.
		if one.x < low.x {
			low.x = one.x
		}
		if one.x > high.x {
			high.x = one.x
		}
		if one.y < low.y {
			low.y = one.y
		}
		if one.y > high.y {
			high.y = one.y
		}
	}
	return fmt.Sprintf("about %s x %s mm", fixed(high.x-low.x), fixed(high.y-low.y))
}

func (b *board) compare(before *board, costs *budget) ([]string, error) {
	parts, touched := compareParts(&before.parts, &b.parts)
	nets, err := compareNets(before.nets, b.nets, touched, costs)
	if err != nil {
		return nil, err
	}
	areas, _ := compareParts(&before.zones, &b.zones)
	for key, fill := range b.fills.all() {
		zone, _ := b.zones.get(key)
		then, existed := before.zones.get(key)
		if was, filled := before.fills.get(key); fill == "" {
			areas = append(areas, fmt.Sprintf("%s (line %d): not filled in this file", zone.name, zone.line))
		} else if existed && filled && then.place != zone.place && was == fill {
			areas = append(areas, fmt.Sprintf("%s (line %d): other outline, but the same filled copper as before", zone.name, zone.line))
		}
	}
	lines := slices.Concat(section("components", parts), section("pads and drawings inside the footprints", b.compareInsides(before)),
		section("connections of the pads", nets), section("tracks and vias by net", b.compareCopper(before)),
		section("copper areas and keep-out areas", limit(areas, "areas")))
	if !before.outline.edges.equal(&b.outline.edges) {
		lines = append(lines, fmt.Sprintf("outline of the board changed: %s -> %s", cmp.Or(before.outline.size, "none"), cmp.Or(b.outline.size, "none")))
	}
	lines = append(lines, section("settings and texts of the board", compareOthers(&before.others, &b.others))...)
	if changed := b.compareCounts(before); changed != "" {
		lines = append(lines, "also changed: "+changed)
	}
	return lines, nil
}

func (b *board) compareCopper(before *board) []string {
	var lines []string
	names := slices.Concat(slices.Collect(maps.Keys(before.copper)), slices.Collect(maps.Keys(b.copper)))
	slices.Sort(names)
	for _, name := range slices.Compact(names) {
		then, now := before.copper[name], b.copper[name]
		if then == nil {
			then = &copper{}
		}
		if now == nil {
			now = &copper{}
		}
		title := cmp.Or(short(name), "without a net")
		if was, is := then.String(), now.String(); was != is {
			lines = append(lines, fmt.Sprintf("%s: %s -> %s", title, was, is))
		} else if !then.places.equal(&now.places) {
			lines = append(lines, fmt.Sprintf("%s: other places, but still %s", title, is))
		}
	}
	return limit(lines, "nets")
}

func (b *board) compareCounts(before *board) string {
	kinds := map[string]int{}
	for _, changed := range []*counter[element]{before.counts.minus(&b.counts), b.counts.minus(&before.counts)} {
		for _, one := range changed.all() {
			kinds[one.value.kind] += one.count
		}
	}
	var found []string
	for _, kind := range slices.Sorted(maps.Keys(kinds)) {
		found = append(found, fmt.Sprintf("%d %s", kinds[kind], short(kind)))
	}
	return strings.Join(found, ", ")
}

// distance from the corner of a box to the opposite one, exact to the last digit. math.Hypot is not, and the sum of some
// tracks would be rounded in the other direction.
func distance(x, y float64) float64 {
	x, y = math.Abs(x), math.Abs(y)
	largest := max(x, y)
	if math.IsInf(largest, 0) || largest == 0 {
		return largest
	}
	_, power := math.Frexp(largest)
	if power < -1023 {
		const smallest = 0x1p-1022 // without it the scale would be infinite
		return smallest * distance(x/smallest, y/smallest)
	}
	scale := math.Ldexp(1, -power)
	sum, low, lower := 1.0, 0.0, 0.0 // the last two are what the sum has lost
	add := func(a, b float64) {
		product := float64(a * b)
		lost := math.FMA(a, b, -product)
		next := sum + product
		low, lower = low+lost, lower+((sum-next)+product)
		sum = next
	}
	x, y = float64(x*scale), float64(y*scale)
	add(x, x)
	add(y, y)
	root := math.Sqrt(sum - 1 + (low + lower))
	add(-root, root)
	rest := sum - 1 + (low + lower)
	return (root + rest/(2*root)) / scale
}

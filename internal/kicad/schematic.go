package kicad

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxNames = 8  // of one component on a sheet that is used several times
	perPin   = 64 // bytes in memory, without the texts
	perLook  = 20 // steps
)

// sheet is what counts in a schematic.
type sheet struct {
	parts  ordered[part]
	nets   []*net
	others counter[element]
	pins   ordered[ordered[string]] // of the symbols in the library of the file, by their number
}

// symbol in the library of the file.
type symbol struct {
	power bool
	pins  map[unit][]*libraryPin // in the order of the file
	count int
}

// unit is a part of a symbol, and its other form. 0 means all.
type unit struct{ number, style string }

type libraryPin struct {
	order              int
	x, y               float64
	called, kind, name string // name: how it is shown, with the kind
	number             string
	hidden             bool
}

func libraryOf(root node) ordered[*symbol] {
	var found ordered[*symbol]
	for one := range root.get("lib_symbols").all("symbol") {
		if one.first() != "" {
			found.set(one.first(), newSymbol(one))
		}
	}
	return found
}

func newSymbol(n node) *symbol {
	found := &symbol{power: n.get("power").exists(), pins: map[unit][]*libraryPin{}}
	for one := range n.all("symbol") {
		of, ok := unitOf(one.first())
		if !ok {
			continue
		}
		for pin := range one.all("pin") {
			at := pin.numbersOf("at", 2)
			added := &libraryPin{order: found.count, x: at[0], y: at[1], called: pin.textOf("name", ""), kind: pin.first(),
				number: pin.textOf("number", ""), hidden: pin.flag("hide", false)}
			var words []string
			for _, word := range []string{added.called, added.kind} {
				if word != "" && word != "~" && word != "passive" {
					words = append(words, short(word))
				}
			}
			if added.name = added.number; len(words) > 0 {
				added.name += " (" + strings.Join(words, ", ") + ")"
			}
			found.pins[of] = append(found.pins[of], added)
			found.count++
		}
	}
	return found
}

// unitOf reads the end of the name of a part of a symbol, which is "_unit_style".
func unitOf(name string) (unit, bool) {
	name = strings.TrimSuffix(name, "\n")
	var found [2]string
	for i := range found {
		start := len(name)
		for start > 0 {
			r, size := utf8.DecodeLastRuneInString(name[:start])
			if !unicode.IsDigit(r) {
				break
			}
			start -= size
		}
		if start == len(name) || start == 0 || name[start-1] != '_' {
			return unit{}, false
		}
		found[i], name = name[start:], name[:start-1]
	}
	return unit{found[1], found[0]}, true
}

// of gives the pins of one unit.
func (s *symbol) of(number, style string) []*libraryPin {
	var found []*libraryPin
	var wanted []unit
	for _, one := range []unit{{"0", "0"}, {"0", style}, {number, "0"}, {number, style}} {
		if !slices.Contains(wanted, one) {
			wanted, found = append(wanted, one), append(found, s.pins[one]...)
		}
	}
	slices.SortFunc(found, func(a, b *libraryPin) int { return a.order - b.order })
	return found
}

// symbolName is the reference, and all of them if the sheet is used several times.
func symbolName(n node, properties *ordered[string]) string {
	var names []string
	for project := range n.get("instances").all("project") {
		for path := range project.all("path") {
			if name := path.textOf("reference", ""); name != "" {
				names = append(names, name)
			}
		}
	}
	if len(names) == 0 {
		name, ok := properties.get("Reference")
		if !ok {
			name = "?"
		}
		names = []string{name}
	}
	slices.Sort(names)
	names = slices.Compact(names)
	names = names[:min(len(names), maxNames)]
	for i, name := range names {
		names[i] = short(name)
	}
	return strings.Join(names, "/")
}

// position of a symbol on the sheet.
type position struct {
	x, y, turn float64
	mirror     string
}

func positionOf(n node) position {
	at := n.numbersOf("at", 3)
	return position{at[0], at[1], modulo(math.RoundToEven(at[2]), 360), n.textOf("mirror", "")}
}

// of a pin. The library counts upwards, the sheet downwards. Only quarter turns are possible.
func (p position) of(pin *libraryPin) (point, error) {
	x, y := pin.x, pin.y
	switch p.turn {
	case 90:
		x, y = -y, x
	case 180:
		x, y = -x, -y
	case 270:
		x, y = y, -x
	}
	switch p.mirror {
	case "x":
		y = -y
	case "y":
		x = -x
	}
	return pointAt(p.x+x, p.y-y)
}

// modulo is never negative.
func modulo(value, by float64) float64 {
	rest := math.Mod(value, by)
	if rest < 0 {
		return rest + by
	}
	return math.Abs(rest) // no -0
}

// placed is a pin on the sheet.
type placed struct {
	at        point
	key, text string
}

// plan collects what is on a sheet before the nets are made.
type plan struct {
	sheet
	groups groups
	// A label, a global label and a power symbol with the same text are one net on a sheet.
	names ordered[[]point]
	pins  []placed
	costs *budget
}

func (p *plan) name(text string, at point) {
	p.costs.work(len(text))
	p.costs.keep(perPin)
	places := p.names.at(text)
	*places = append(*places, at)
}

func (p *plan) pin(at point, key, text string) {
	p.costs.keep(perPin + len(key) + len(text))
	p.pins = append(p.pins, placed{at, key, text})
}

func sheetOf(root node, costs *budget) (*sheet, error) {
	p := &plan{groups: groups{number: map[point]int{}}, costs: costs}
	wires, err := wiresOf(root, &p.groups)
	if err != nil {
		return nil, err
	}
	var points []point
	for one := range root.all("junction", "label", "global_label", "hierarchical_label") {
		at, err := placeOf(one)
		if err != nil {
			return nil, err
		}
		points = append(points, at)
		if text := one.first(); text != "" && one.name() != "junction" {
			p.name(text, at)
		}
	}
	if err := attach(points, wires, &p.groups, costs); err != nil {
		return nil, err
	}
	library, number := libraryOf(root), 0
	for one := range root.all("symbol") {
		if err := p.symbol(one, fmt.Sprintf("symbol %d", number), &library); err != nil {
			return nil, err
		}
		number++
	}
	for one := range root.all("sheet") {
		if err := p.subsheet(one); err != nil {
			return nil, err
		}
	}
	if err := p.connect(root); err != nil {
		return nil, err
	}
	for one := range root.all("text", "text_box", "sheet", "title_block", "bus", "bus_alias") {
		other := element{one.name(), one}
		p.others.add(other.key(), other)
	}
	for one := range root.get("lib_symbols").all("symbol") {
		if title := one.first(); title != "" {
			p.sheet.pins.set(title, pinsByNumber(one))
		}
	}
	return &p.sheet, nil
}

func (p *plan) symbol(n node, otherwise string, library *ordered[*symbol]) error {
	fields, key := properties(n), n.id(otherwise)
	id := n.textOf("lib_id", "")
	name := n.textOf("lib_name", "")
	if name == "" {
		name = id
	}
	kind, known := library.get(name)
	reference := symbolName(n, &fields)
	number, style := n.textOf("unit", "1"), n.textOf("body_style", "")
	if style == "" {
		style = n.textOf("convert", "1")
	}
	// Power symbols name a net. In old libraries only their reference tells what they are.
	power := known && (kind.power || strings.HasPrefix(reference, "#"))
	if !power {
		p.parts.set(key, component(n, id, reference, number, &fields))
	}
	if !known {
		return nil
	}
	value, named := fields.get("Value")
	where := positionOf(n)
	for _, pin := range kind.of(number, style) {
		at, err := where.of(pin)
		if err != nil {
			return err
		}
		switch {
		case power && pin.kind != "power_in": // PWR_FLAG has an output and names nothing
		case power && named:
			p.name(value, at)
		case power:
			p.name(pin.called, at)
		default:
			if pin.kind == "power_in" && pin.hidden {
				p.name(pin.called, at)
			}
			p.pin(at, key+" "+pin.number, reference+"."+pin.name)
		}
		if p.costs.work(perLook); p.costs.over() {
			return tooMuch()
		}
	}
	return nil
}

func component(n node, id, reference, number string, fields *ordered[string]) part {
	var found ordered[string]
	found.set("Symbol", id)
	for name, value := range fields.all() {
		if name != "Reference" {
			found.set(name, value)
		}
	}
	for _, flag := range []struct {
		name, text string
		usual      bool
	}{{"in_bom", "in the BOM", true}, {"on_board", "on the board", true}, {"dnp", "do not populate", false}} {
		if state := n.flag(flag.name, flag.usual); state != flag.usual {
			found.set(flag.text, map[bool]string{true: "yes", false: "no"}[state])
		}
	}
	if number != "1" {
		reference += " unit " + number
	}
	return part{n.line(), reference, found, n.get("at").key(asWritten) + " " + n.textOf("mirror", "")}
}

func (p *plan) subsheet(n node) error {
	fields, key := properties(n), n.id("")
	title := "?"
	for _, name := range []string{"Sheetname", "Sheet name"} {
		if found, ok := fields.get(name); ok {
			title = short(found)
			break
		}
	}
	for pin := range n.all("pin") {
		name := pin.first()
		if name == "" {
			continue
		}
		at, err := placeOf(pin)
		if err != nil {
			return err
		}
		if p.pin(at, key+" "+name, "sheet "+title+"."+short(name)); p.costs.over() {
			return tooMuch()
		}
	}
	return nil
}

// connect makes the nets.
func (p *plan) connect(root node) error {
	for _, places := range p.names.all() {
		for _, place := range places[1:] {
			p.groups.join(places[0], place)
		}
	}
	of := map[int]*net{}
	netAt := func(at point) *net {
		group := p.groups.find(at)
		if of[group] == nil {
			of[group] = &net{}
			p.nets = append(p.nets, of[group])
		}
		return of[group]
	}
	for text, places := range p.names.all() {
		netAt(places[0]).name(text)
	}
	for _, pin := range p.pins {
		netAt(pin.at).pins.set(pin.key, pin.text)
	}
	for one := range root.all("no_connect") {
		at, err := placeOf(one)
		if err != nil {
			return err
		}
		netAt(at).closed = true
	}
	return nil
}

func pinsByNumber(n node) ordered[string] {
	var found ordered[string]
	for one := range n.all("symbol") {
		for pin := range one.all("pin") {
			found.set(pin.textOf("number", ""), fmt.Sprintf("%s (%s)", pin.textOf("name", ""), pin.first()))
		}
	}
	return found
}

func (s *sheet) compare(before *sheet, costs *budget) ([]string, error) {
	parts, touched := compareParts(&before.parts, &s.parts)
	nets, err := compareNets(before.nets, s.nets, touched, costs)
	if err != nil {
		return nil, err
	}
	var pins []string
	for name, now := range s.pins.all() {
		then, existed := before.pins.get(name)
		if !existed {
			continue
		}
		for _, number := range union(&then, &now) {
			was, is := "missing", "missing"
			if found, ok := then.get(number); ok {
				was = found
			}
			if found, ok := now.get(number); ok {
				is = found
			}
			if was != is {
				pins = append(pins, fmt.Sprintf("%s pin %s: %s -> %s", short(name), number, was, is))
			}
		}
	}
	return slices.Concat(section("components", parts), section("connections on this sheet, found from wires and labels", nets),
		section("pins of the symbols in this file", limit(pins, "pins")), section("other elements", compareOthers(&before.others, &s.others))), nil
}

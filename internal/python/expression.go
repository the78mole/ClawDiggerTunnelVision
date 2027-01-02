package python

import "strings"

// startsExpression says whether a value can begin here, also one with a star.
func (p *parser) startsExpression() bool {
	switch p.tokens[p.at].kind {
	case number, imaginary, text, begin:
		return true
	case name:
		return p.isNameAt(p.at) || p.isOne("not", "lambda", "await", "None", "True", "False")
	}
	return p.isOne("(", "[", "{", "+", "-", "~", "*", "...")
}

// listed gives the first value, or a tuple if a comma follows.
func (p *parser) listed(first *node, read func() *node) *node {
	if !p.is(",") {
		return first
	}
	all := newNode(tuple, first.line, first)
	for p.take(",") && p.startsExpression() {
		all.children = append(all.children, read())
	}
	return all
}

func (p *parser) starExpressions() *node { return p.listed(p.starExpression(), p.starExpression) }

func (p *parser) starExpression() *node {
	if line := p.line(); p.take("*") {
		return newNode(starred, line, p.binary(0))
	}
	return p.expression()
}

func (p *parser) starNamed() *node {
	if p.is("*") {
		return p.starExpression()
	}
	return p.named()
}

// named is an expression that can give its value a name.
func (p *parser) named() *node {
	if line := p.line(); p.isNameAt(p.at) && p.textAt(p.at+1) == ":=" {
		target := newNode(word, line)
		target.text = p.name()
		p.skip(1)
		return newNode(other, line, target, p.expression())
	}
	return p.expression()
}

func (p *parser) expression() *node {
	line := p.line()
	if p.take("lambda") {
		parameters := p.parameters(":", false)
		p.need(":")
		return newNode(other, line, parameters, p.deeper(ofLambda, p.expression))
	}
	one := p.either()
	if p.take("if") {
		test := p.either()
		p.need("else")
		return newNode(other, line, test, one, p.deeper(ofOperation, p.expression))
	}
	return one
}

func (p *parser) either() *node {
	return p.joined("or", func() *node { return p.joined("and", p.not) })
}

func (p *parser) joined(word string, read func() *node) *node {
	one := read()
	if !p.is(word) {
		return one
	}
	all := newNode(other, one.line, one)
	for p.take(word) {
		all.children = append(all.children, read())
	}
	return all
}

func (p *parser) not() *node {
	if line := p.line(); p.take("not") {
		return newNode(other, line, p.deeper(ofOperation, p.not))
	}
	line, one := p.line(), p.binary(0)
	for {
		switch {
		case p.isOne("==", "!=", "<", "<=", ">", ">=", "in"):
			p.skip(1)
		case p.is("not") && p.textAt(p.at+1) == "in":
			p.skip(2)
		case p.take("is"):
			p.take("not")
		default:
			return one
		}
		one = newNode(other, line, one, p.binary(0))
	}
}

// The operators with two values, the weakest first.
var levels = [][]string{{"|"}, {"^"}, {"&"}, {"<<", ">>"}, {"+", "-"}, {"*", "/", "//", "%", "@"}}

func (p *parser) binary(level int) *node {
	if level == len(levels) {
		return p.factor()
	}
	line, one := p.line(), p.binary(level+1)
	for p.isOne(levels[level]...) {
		kind := other
		if level == 4 {
			kind = sum
		}
		p.skip(1)
		one = newNode(kind, line, one, p.binary(level+1))
	}
	return one
}

func (p *parser) factor() *node {
	line := p.line()
	if p.isOne("+", "-", "~") {
		kind := negative
		if p.is("~") {
			kind = other
		}
		p.skip(1)
		return newNode(kind, line, p.deeper(ofOperation, p.factor))
	}
	var one *node
	if p.take("await") {
		one = newNode(other, line, p.primary())
	} else {
		one = p.primary()
	}
	if p.take("**") {
		return newNode(other, line, one, p.deeper(ofLambda, p.factor))
	}
	return one
}

// primary is a value with everything that hangs on it: members, calls and indices.
func (p *parser) primary() *node {
	line, one := p.line(), p.atom()
	for {
		switch {
		case p.take("."):
			p.name()
			one = newNode(attribute, line, one)
		case p.take("("):
			function := one
			one = p.deeper(ofCall, func() *node { return newNode(call, line, append([]*node{function}, p.arguments(true)...)...) })
		case p.take("["):
			one = newNode(subscript, line, one, p.deeper(ofCall, p.index))
		default:
			return one
		}
	}
}

// index has one value or several, and the closing bracket.
func (p *parser) index() *node {
	all := newNode(tuple, p.line(), p.slice())
	if p.take(",") {
		return p.several(all, "]", nil, p.slice)
	}
	p.need("]")
	return all.children[0]
}

func (p *parser) slice() *node {
	line := p.line()
	if p.take("*") {
		return newNode(starred, line, p.expression())
	}
	one := newNode(other, line)
	if !p.is(":") {
		named := p.textAt(p.at+1) == ":="
		first := p.named()
		if !p.is(":") {
			return first
		}
		if one.children = append(one.children, first); named {
			p.fail()
		}
	}
	p.need(":")
	if p.startsExpression() {
		one.children = append(one.children, p.expression())
	}
	if p.take(":") && p.startsExpression() {
		one.children = append(one.children, p.expression())
	}
	return one
}

// arguments of a call until its closing bracket. alone: a generator may be the only one without brackets of its own.
func (p *parser) arguments(alone bool) []*node {
	var values, names []*node
	pairs := false
	for !p.is(")") {
		line := p.line()
		switch {
		case p.take("**"):
			names, pairs = append(names, newNode(argument, line, p.expression())), true
		case p.take("*"):
			if pairs {
				p.fail()
			}
			values = append(values, newNode(starred, line, p.expression()))
		case p.isNameAt(p.at) && p.textAt(p.at+1) == "=":
			one := newNode(argument, line)
			one.text = p.name()
			p.skip(1)
			one.children = append(one.children, p.expression())
			names = append(names, one)
		default:
			if len(names) > 0 {
				p.fail()
			}
			if values = append(values, p.named()); p.isLoop() {
				values[len(values)-1] = newNode(other, line, append([]*node{values[len(values)-1]}, p.loops()...)...)
				if !alone || len(values) > 1 || !p.is(")") {
					p.fail()
				}
			}
		}
		if !p.take(",") {
			break
		}
	}
	p.need(")")
	return append(values, names...)
}

func (p *parser) isLoop() bool { return p.is("for") || p.is("async") && p.textAt(p.at+1) == "for" }

// loops of a comprehension or generator.
func (p *parser) loops() []*node {
	var found []*node
	for p.isLoop() {
		p.take("async")
		one := newNode(other, p.line())
		p.need("for")
		target := p.targets()
		p.need("in")
		one.children = append(one.children, target, p.either())
		for p.take("if") {
			one.children = append(one.children, p.either())
		}
		found = append(found, one)
	}
	return found
}

func (p *parser) targets() *node { return p.listed(p.target(), p.target) }

func (p *parser) target() *node {
	line, several := p.line(), p.take("*")
	one := p.primary()
	if !one.canTake() {
		p.fail()
	}
	if several {
		return newNode(starred, line, one)
	}
	return one
}

func (p *parser) atom() *node {
	line := p.line()
	now := p.tokens[p.at]
	switch now.kind {
	case number, imaginary:
		p.skip(1)
		return newNode(map[bool]sort{true: whole, false: complexNumber}[now.kind == number], line)
	case text, begin:
		return p.strings()
	case name:
		if p.isOne("None", "True", "False") {
			p.skip(1)
			return newNode(constant, line)
		}
		one := newNode(word, line)
		one.text = p.name()
		return one
	}
	switch {
	case p.take("..."):
		return newNode(constant, line)
	case p.take("("):
		return p.deeper(ofBrackets, func() *node { return p.inBrackets(line) })
	case p.take("["):
		return p.deeper(ofBrackets, func() *node { return p.several(newNode(list, line), "]", nil, p.starNamed) })
	case p.take("{"):
		return p.deeper(ofBrackets, func() *node { return p.inBraces(line) })
	}
	p.fail()
	return newNode(other, line)
}

// several values until the closing bracket, or a comprehension. first was read already, or is nil.
func (p *parser) several(all *node, closing string, first *node, read func() *node) *node {
	for one := first; one != nil || !p.is(closing); one = nil {
		if one == nil {
			one = read()
		}
		if all.children = append(all.children, one); p.isLoop() {
			if len(all.children) > 1 || one.kind == starred {
				p.fail()
			}
			all.kind, all.children = other, append(all.children, p.loops()...)
			break
		}
		if !p.take(",") {
			break
		}
	}
	p.need(closing)
	return all
}

// inBrackets is a tuple, a generator or only a value.
func (p *parser) inBrackets(line int32) *node {
	if p.is("yield") {
		one := p.yield()
		p.need(")")
		return one
	}
	all := p.several(newNode(tuple, line), ")", nil, p.starNamed)
	if all.kind == other || len(all.children) != 1 || p.failed || p.textAt(p.at-2) == "," {
		return all
	}
	if all.children[0].kind == starred {
		p.fail()
	}
	return all.children[0]
}

// inBraces is a set, a dictionary or a comprehension of them.
func (p *parser) inBraces(line int32) *node {
	if p.take("}") {
		return newNode(dict, line)
	}
	if !p.is("**") {
		named := p.textAt(p.at+1) == ":="
		first := p.starNamed()
		if !p.is(":") {
			return p.several(newNode(set, line), "}", first, p.starNamed)
		}
		if first.kind == starred || named {
			p.fail()
		}
		p.skip(1)
		value := p.expression()
		if p.isLoop() {
			one := newNode(other, line, append([]*node{first, value}, p.loops()...)...)
			p.need("}")
			return one
		}
		return p.pairs(newNode(dict, line), first, value)
	}
	return p.pairs(newNode(dict, line), nil, nil)
}

// pairs of a dictionary, after the first one if it was read already.
func (p *parser) pairs(all, key, value *node) *node {
	var keys, values []*node
	if key != nil {
		keys, values = append(keys, key), append(values, value)
		if !p.take(",") {
			p.need("}")
			all.children = []*node{key, value}
			return all
		}
	}
	for !p.is("}") {
		if p.take("**") {
			all.kind = other // no plain value
			values = append(values, p.binary(0))
		} else {
			keys = append(keys, p.expression())
			p.need(":")
			values = append(values, p.expression())
		}
		if !p.take(",") {
			break
		}
	}
	p.need("}")
	all.children = append(keys, values...)
	return all
}

// strings that stand next to each other are one.
func (p *parser) strings() *node {
	one := newNode(str, p.line())
	var content strings.Builder
	plain, formatted, bytes, template := false, false, false, false
	for {
		now := p.tokens[p.at]
		if now.kind != text && now.kind != begin {
			break
		}
		source := p.source[now.from:now.to]
		prefix := strings.ToLower(source[:strings.IndexAny(source, `'"`)])
		raw := strings.Contains(prefix, "r")
		p.skip(1)
		if now.kind == begin {
			template = template || strings.Contains(prefix, "t")
			formatted = formatted || strings.Contains(prefix, "f")
			one.children = append(one.children, p.fields(raw)...)
			p.needKind(finish)
			continue
		}
		source = source[len(prefix):]
		size := 1
		if len(source) >= 6 && source[1] == source[0] && source[2] == source[0] {
			size = 3
		}
		source = source[size : len(source)-size]
		isBytes := strings.Contains(prefix, "b")
		if isBytes && strings.ContainsFunc(source, func(r rune) bool { return r >= 0x80 }) {
			p.fail()
		}
		if !raw {
			var ok bool
			if source, ok = unescaped(source, isBytes); !ok {
				p.fail()
			}
		}
		content.WriteString(source)
		bytes, plain = bytes || isBytes, plain || !isBytes
	}
	if bytes && (plain || formatted) || template && (bytes || plain || formatted) {
		p.fail()
	}
	one.text = content.String()
	switch {
	case formatted || template:
		one.kind, one.text = other, ""
	case bytes:
		one.kind, one.text = constant, ""
	}
	return one
}

// fields of a formatted string, or of the format of a field.
func (p *parser) fields(raw bool) []*node {
	var found []*node
	for {
		now := p.tokens[p.at]
		switch {
		case now.kind == middle:
			if !raw {
				if _, ok := unescaped(p.source[now.from:now.to], false); !ok {
					p.fail()
					return nil
				}
			}
			p.skip(1)
		case p.take("{"):
			found = append(found, p.field(raw))
		default:
			return found
		}
	}
}

func (p *parser) field(raw bool) *node {
	one := newNode(other, p.line(), p.deeper(ofCall, p.right))
	p.take("=")
	if p.take("!") {
		behind := p.tokens[p.at-1].to == p.tokens[p.at].from
		if conversion := p.name(); !behind || conversion != "s" && conversion != "r" && conversion != "a" {
			p.fail()
		}
	}
	if p.take(":") {
		if format := newNode(other, p.line(), p.fields(raw)...); len(format.children) > 0 {
			one.children = append(one.children, format)
		}
	}
	p.need("}")
	return one
}

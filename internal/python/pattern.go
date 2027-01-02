package python

// match reads the statement with this name. nil: the word is only a name here.
func (p *parser) match(line int32) *node {
	p.skip(1)
	one := newNode(other, line, p.listed(p.starNamed(), p.starNamed))
	if one.children[0].kind == starred || !p.take(":") || !p.has(newline) {
		return nil
	}
	p.skip(1)
	if !p.has(indent) {
		return nil
	}
	for p.skip(1); !p.has(dedent) && !p.failed; {
		part := newNode(other, p.line())
		p.need("case")
		if part.children = append(part.children, p.patterns()); p.take("if") {
			part.children = append(part.children, p.named())
		}
		part.children = append(part.children, p.block()...)
		one.children = append(one.children, part)
	}
	p.needKind(dedent)
	return one
}

// patterns also takes a list without brackets.
func (p *parser) patterns() *node {
	line, isStar := p.line(), p.is("*")
	one := p.starPattern()
	if !p.take(",") {
		if isStar {
			p.fail()
		}
		return one
	}
	all := newNode(other, line, one)
	for !p.isOne(":", "if", ")") {
		if all.children = append(all.children, p.starPattern()); !p.take(",") {
			break
		}
	}
	return all
}

func (p *parser) starPattern() *node {
	if line := p.line(); p.take("*") {
		p.name()
		return newNode(other, line)
	}
	return p.pattern()
}

func (p *parser) pattern() *node {
	one := p.closedPattern()
	if p.is("|") {
		one = newNode(other, one.line, one)
		for p.take("|") {
			one.children = append(one.children, p.closedPattern())
		}
	}
	if p.take("as") {
		p.capture()
		one = newNode(other, one.line, one)
	}
	return one
}

// capture gives a value a name.
func (p *parser) capture() {
	if p.name() == "_" {
		p.fail()
	}
}

func (p *parser) closedPattern() *node {
	line := p.line()
	switch {
	case p.has(text) || p.has(begin):
		return newNode(other, line, p.strings())
	case p.has(number) || p.has(imaginary) || p.is("-"):
		return newNode(other, line, p.numberPattern())
	case p.isOne("None", "True", "False"):
		p.skip(1)
		return newNode(other, line)
	case p.take("("):
		if p.take(")") {
			return newNode(other, line)
		}
		one := p.patterns()
		p.need(")")
		return one
	case p.take("["):
		return p.severalPatterns(newNode(other, line), "]", p.starPattern)
	case p.take("{"):
		return p.mapping(line)
	}
	one, dots := newNode(word, line), false
	for one.text = p.name(); p.take("."); dots = true {
		p.name()
		one = newNode(attribute, line, one)
	}
	if p.take("(") {
		named := false
		return p.severalPatterns(newNode(other, line, one), ")", func() *node {
			if p.isNameAt(p.at) && p.textAt(p.at+1) == "=" {
				named = true
				p.skip(2)
			} else if named {
				p.fail()
			}
			return p.pattern()
		})
	}
	if dots {
		return newNode(other, line, one)
	}
	return newNode(other, line)
}

func (p *parser) severalPatterns(all *node, closing string, read func() *node) *node {
	for !p.is(closing) {
		one := read() // it can also add something
		if all.children = append(all.children, one); !p.take(",") {
			break
		}
	}
	p.need(closing)
	return all
}

// numberPattern is a number with its sign, or a complex one as a sum.
func (p *parser) numberPattern() *node {
	line := p.line()
	negated := p.take("-")
	isReal := p.has(number)
	if !isReal && !p.has(imaginary) {
		p.fail()
		return newNode(other, line)
	}
	if p.skip(1); p.isOne("+", "-") {
		if p.skip(1); !isReal {
			p.fail()
		}
		p.needKind(imaginary)
	}
	if negated {
		return newNode(other, line, newNode(other, line))
	}
	return newNode(other, line)
}

func (p *parser) mapping(line int32) *node {
	all, rest := newNode(other, line), false
	return p.severalPatterns(all, "}", func() *node {
		at := p.line()
		if rest {
			p.fail()
		}
		if rest = p.take("**"); rest {
			p.capture()
			return newNode(other, at)
		}
		key := newNode(other, at)
		switch {
		case p.has(text) || p.has(begin):
			key = p.strings()
		case p.isOne("None", "True", "False"):
			p.skip(1)
		case p.isNameAt(p.at):
			if p.dotted(); p.textAt(p.at-2) != "." {
				p.fail()
			}
		default:
			key = p.numberPattern()
		}
		p.need(":")
		all.children = append(all.children, key)
		return p.pattern()
	})
}

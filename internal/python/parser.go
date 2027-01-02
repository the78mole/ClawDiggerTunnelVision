package python

import "strings"

// maxDepth of everything that is nested, such as brackets, "not not a" or a long "elif". The interpreter gives up at about the
// same depth. Without a limit, a small file could end this program.
const (
	maxDepth    = 5968
	ofBlock     = 6
	ofCall      = 24
	ofBrackets  = 29
	ofOperation = 1
	ofLambda    = 2 // and powers
)

// parser reads statements. After an error it stands at the last token, where every loop ends.
type parser struct {
	source string
	tokens []token
	at     int
	depth  int
	failed bool
}

var keywords = func() map[string]bool {
	found := map[string]bool{}
	for _, one := range strings.Fields("False None True and as assert async await break class continue def del elif else except finally for " +
		"from global if import in is lambda nonlocal not or pass raise return try while with yield") {
		found[one] = true
	}
	return found
}()

func (p *parser) fail() {
	p.failed = true
	p.at = len(p.tokens) - 1
}

// skip so many tokens, but never the last one.
func (p *parser) skip(count int) { p.at = min(p.at+count, len(p.tokens)-1) }

func (p *parser) line() int32 { return p.tokens[p.at].line }

func (p *parser) has(kind kind) bool { return p.tokens[p.at].kind == kind }

func (p *parser) textAt(at int) string {
	if one := p.tokens[min(at, len(p.tokens)-1)]; one.kind == name || one.kind == sign {
		return p.source[one.from:min(int(one.to), len(p.source))]
	}
	return ""
}

func (p *parser) is(word string) bool { return p.textAt(p.at) == word }

func (p *parser) isOne(words ...string) bool {
	now := p.textAt(p.at)
	for _, word := range words {
		if now == word && now != "" {
			return true
		}
	}
	return false
}

func (p *parser) take(word string) bool {
	if p.is(word) {
		p.skip(1)
		return true
	}
	return false
}

func (p *parser) need(word string) {
	if !p.take(word) {
		p.fail()
	}
}

func (p *parser) needKind(kind kind) {
	if p.has(kind) && !p.failed {
		p.skip(1)
	} else {
		p.fail()
	}
}

func (p *parser) isNameAt(at int) bool {
	return p.tokens[min(at, len(p.tokens)-1)].kind == name && !keywords[p.textAt(at)]
}

func (p *parser) name() string {
	if !p.isNameAt(p.at) {
		p.fail()
		return ""
	}
	p.skip(1)
	return p.textAt(p.at - 1)
}

// deeper reads something that stands in something of its own kind.
func (p *parser) deeper(cost int, read func() *node) *node {
	p.depth += cost
	defer func() { p.depth -= cost }()
	if p.depth > maxDepth {
		p.fail()
		return newNode(other, 0)
	}
	return read()
}

func (p *parser) program() *node {
	root := newNode(other, 1)
	for !p.has(end) {
		root.children = append(root.children, p.statement()...)
	}
	return root
}

func (p *parser) statement() []*node {
	line := p.line()
	switch p.textAt(p.at) {
	case "if":
		p.skip(1)
		return []*node{p.condition(line)}
	case "while":
		p.skip(1)
		test := p.named()
		return []*node{newNode(other, line, append([]*node{test}, append(p.block(), p.otherwise()...)...)...)}
	case "for", "with", "def", "class", "@", "async":
		return []*node{p.compound(line)}
	case "try":
		p.skip(1)
		return []*node{p.try(line)}
	case "match":
		before := *p
		if one := p.match(line); one != nil {
			return []*node{one}
		}
		*p = before
	}
	return p.simpleOnes()
}

func (p *parser) compound(line int32) *node {
	var decorators []*node
	for p.take("@") {
		decorators = append(decorators, p.named())
		p.needKind(newline)
	}
	if line = p.line(); p.take("async") && !p.isOne("def", "for", "with") || decorators != nil && !p.isOne("def", "class") {
		p.fail()
	}
	switch {
	case p.take("for"):
		target := p.targets()
		p.need("in")
		one := newNode(other, line, target, p.starExpressions())
		one.children = append(append(one.children, p.block()...), p.otherwise()...)
		return one
	case p.take("with"):
		return newNode(other, line, append(p.withItems(), p.block()...)...)
	case p.take("def"):
		return p.definition(function, line, decorators)
	case p.take("class"):
		return p.definition(class, line, decorators)
	}
	p.fail()
	return newNode(other, line)
}

func (p *parser) definition(kind sort, line int32, decorators []*node) *node {
	one := newNode(kind, line)
	one.text, one.top = p.name(), line
	generic := p.typeParameters()
	var returns []*node
	if kind == function {
		p.need("(")
		one.children = append(one.children, p.parameters(")", true))
		p.need(")")
		if p.take("->") {
			returns = append(returns, p.expression())
		}
	} else if p.take("(") {
		one.children = p.arguments(false)
	}
	one.children = append(append(append(append(one.children, p.block()...), decorators...), returns...), generic...)
	for _, decorator := range decorators {
		one.top = min(one.top, decorator.line)
	}
	at := p.at - 1
	for at > 0 && (p.tokens[at].kind == newline || p.tokens[at].kind == indent || p.tokens[at].kind == dedent) {
		at--
	}
	one.last = p.tokens[max(at, 0)].last
	return one
}

// block of statements after a colon.
func (p *parser) block() []*node {
	p.need(":")
	if !p.has(newline) {
		return p.simpleOnes()
	}
	p.skip(1)
	p.needKind(indent)
	found := p.deeper(ofBlock, func() *node {
		all := newNode(other, 0)
		for !p.has(dedent) && !p.has(end) {
			all.children = append(all.children, p.statement()...)
		}
		return all
	})
	p.needKind(dedent)
	return found.children
}

func (p *parser) otherwise() []*node {
	if p.take("else") {
		return p.block()
	}
	return nil
}

func (p *parser) condition(line int32) *node {
	one := newNode(other, line, p.named())
	one.children = append(one.children, p.block()...)
	if next := p.line(); p.take("elif") {
		one.children = append(one.children, p.deeper(ofOperation, func() *node { return p.condition(next) }))
		return one
	}
	one.children = append(one.children, p.otherwise()...)
	return one
}

func (p *parser) try(line int32) *node {
	one := newNode(other, line, p.block()...)
	handlers, groups := 0, false
	for ; p.is("except"); handlers++ {
		handler := newNode(other, p.line())
		p.skip(1)
		group := p.take("*")
		if handlers > 0 && group != groups || group && p.is(":") {
			p.fail()
		}
		if groups = group; !p.is(":") {
			caught := p.expression()
			if p.is(",") {
				caught = p.listed(caught, p.expression)
			} else if p.take("as") {
				p.name()
			}
			handler.children = append(handler.children, caught)
		}
		handler.children = append(handler.children, p.block()...)
		one.children = append(one.children, handler)
	}
	if handlers > 0 {
		one.children = append(one.children, p.otherwise()...)
	}
	if p.take("finally") {
		one.children = append(one.children, p.block()...)
	} else if handlers == 0 {
		p.fail()
	}
	return one
}

// withItems reads them with brackets around all of them, or without.
func (p *parser) withItems() []*node {
	if p.is("(") {
		before := *p
		p.skip(1)
		found := p.withItemsUntil(")")
		if p.need(")"); p.is(":") && len(found) > 0 {
			return found
		}
		*p = before
	}
	return p.withItemsUntil("")
}

func (p *parser) withItemsUntil(closing string) []*node {
	var found []*node
	for closing == "" || !p.is(closing) {
		item := newNode(other, p.line(), p.expression())
		if p.take("as") {
			item.children = append(item.children, p.target())
		}
		found = append(found, item)
		if !p.take(",") {
			break
		}
	}
	return found
}

func (p *parser) simpleOnes() []*node {
	var found []*node
	for {
		found = append(found, p.simple())
		if !p.take(";") || p.has(newline) {
			break
		}
	}
	p.needKind(newline)
	return found
}

func (p *parser) simple() *node {
	line := p.line()
	one := newNode(other, line)
	word := p.textAt(p.at)
	if word == "type" && p.isNameAt(p.at+1) {
		p.skip(1)
		alias := newNode(other, p.line())
		p.name()
		one.children = append([]*node{alias}, p.typeParameters()...)
		p.need("=")
		one.children = append(one.children, p.expression())
		return one
	}
	switch word {
	case "pass", "break", "continue":
		p.skip(1)
	case "return":
		if p.skip(1); p.startsExpression() {
			one.children = append(one.children, p.starExpressions())
		}
	case "raise":
		if p.skip(1); p.startsExpression() {
			if one.children = append(one.children, p.expression()); p.take("from") {
				one.children = append(one.children, p.expression())
			}
		}
	case "assert":
		p.skip(1)
		if one.children = append(one.children, p.expression()); p.take(",") {
			one.children = append(one.children, p.expression())
		}
	case "global", "nonlocal":
		p.skip(1)
		for p.name(); p.take(","); {
			p.name()
		}
	case "del":
		p.skip(1)
		deleted := p.listed(p.primary(), p.primary)
		if !deleted.canBeDeleted() {
			p.fail()
		}
		one.children = append(one.children, deleted)
	case "import":
		p.skip(1)
		p.imported(true)
		for p.take(",") {
			p.imported(true)
		}
	case "from":
		p.skip(1)
		p.importFrom()
	default:
		return p.assignment(line)
	}
	return one
}

func (p *parser) dotted() {
	for p.name(); p.take("."); {
		p.name()
	}
}

func (p *parser) imported(dots bool) {
	if dots {
		p.dotted()
	} else {
		p.name()
	}
	if p.take("as") {
		p.name()
	}
}

func (p *parser) importFrom() {
	relative := false
	for p.take(".") || p.take("...") {
		relative = true
	}
	if !relative || !p.is("import") {
		p.dotted()
	}
	p.need("import")
	switch {
	case p.take("*"):
	case p.take("("):
		for p.imported(false); p.take(",") && !p.is(")"); {
			p.imported(false)
		}
		p.need(")")
	default:
		for p.imported(false); p.take(","); {
			p.imported(false)
		}
	}
}

var changes = []string{"+=", "-=", "*=", "@=", "/=", "%=", "&=", "|=", "^=", "<<=", ">>=", "**=", "//="}

func (p *parser) assignment(line int32) *node {
	one := newNode(other, line, p.right())
	first := one.children[0]
	single := first.canTake() && first.kind != tuple && first.kind != list
	switch {
	case p.is(":"):
		p.skip(1)
		if one.children = append(one.children, p.expression()); p.take("=") {
			one.children = append(one.children, p.right())
		}
		if !single {
			p.fail()
		}
	case p.isOne(changes...):
		p.skip(1)
		if one.children = append(one.children, p.right()); !single {
			p.fail()
		}
	default:
		for p.is("=") {
			target := one.children[len(one.children)-1]
			if target.kind == starred {
				target = target.children[0]
			}
			if p.skip(1); !target.canTake() {
				p.fail()
			}
			one.children = append(one.children, p.right())
		}
	}
	return one
}

// right side of an assignment.
func (p *parser) right() *node {
	if p.is("yield") {
		return p.yield()
	}
	return p.starExpressions()
}

func (p *parser) yield() *node {
	one := newNode(other, p.line())
	p.need("yield")
	if p.take("from") {
		one.children = append(one.children, p.expression())
	} else if p.startsExpression() {
		one.children = append(one.children, p.starExpressions())
	}
	return one
}

// typeParameters of a function, a class or a type.
func (p *parser) typeParameters() []*node {
	if !p.take("[") {
		return nil
	}
	var found []*node
	for {
		one := newNode(other, p.line())
		several := p.take("*")
		pairs := !several && p.take("**")
		if p.name(); !several && !pairs && p.take(":") {
			one.children = append(one.children, p.expression())
		}
		if p.take("=") {
			if several {
				one.children = append(one.children, p.starExpression())
			} else {
				one.children = append(one.children, p.expression())
			}
		}
		if found = append(found, one); !p.take(",") || p.is("]") {
			break
		}
	}
	p.need("]")
	return found
}

// parameters of a function or a lambda.
func (p *parser) parameters(closing string, annotated bool) *node {
	var plain, rest, named, namedDefaults, pairs, defaults []*node
	slash, star, needsNamed := false, false, false
	parameter := func(several bool) *node {
		one := newNode(other, p.line())
		p.name()
		if annotated && p.take(":") {
			if several {
				one.children = append(one.children, p.starExpression())
			} else {
				one.children = append(one.children, p.expression())
			}
		}
		return one
	}
	for !p.is(closing) && !p.failed {
		switch {
		case p.take("/"):
			if slash || star || len(plain) == 0 {
				p.fail()
			}
			slash = true
		case p.take("**"):
			pairs = append(pairs, parameter(false))
			if p.take(","); needsNamed || !p.is(closing) {
				p.fail()
			}
		case p.take("*"):
			if star {
				p.fail()
			}
			if star, needsNamed = true, p.is(","); !needsNamed {
				rest = append(rest, parameter(true))
			}
		default:
			one := parameter(false)
			if star {
				named, needsNamed = append(named, one), false
			} else {
				plain = append(plain, one)
			}
			if p.take("=") {
				if star {
					namedDefaults = append(namedDefaults, p.expression())
				} else {
					defaults = append(defaults, p.expression())
				}
			} else if !star && len(defaults) > 0 {
				p.fail()
			}
		}
		if !p.take(",") {
			break
		}
	}
	if needsNamed {
		p.fail()
	}
	one := newNode(other, 0)
	for _, more := range [][]*node{plain, rest, named, namedDefaults, pairs, defaults} {
		one.children = append(one.children, more...)
	}
	return one
}

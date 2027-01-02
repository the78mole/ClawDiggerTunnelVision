package analysers

import (
	"bytes"
	"encoding/xml"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Checks whether an XML file is well-formed (https://www.w3.org/TR/xml/ and https://www.w3.org/TR/xml-names/).
//
// encoding/xml is too lenient for that: among others, it accepts attributes that occur twice, prefixes without a namespace,
// several root elements and any content of a DOCTYPE. This one only looks for the first error and keeps no values. It calls
// itself for nothing but an entity inside of an entity.

const (
	xmlNamespace   = "http://www.w3.org/XML/1998/namespace"
	xmlnsNamespace = "http://www.w3.org/2000/xmlns/"
	maxEntities    = 1000    // inside of each other
	freeExpansion  = 8 << 20 // bytes that entities may always become
	maxExpansion   = 100     // times the size of the file, beyond that
	blanks         = " \t\r\n"
	badToken       = "not well-formed (invalid token)"
	notClosed      = "unclosed token"
	noElement      = "no element found"
)

// xmlError ends the check. Only inside of this file it is a panic, which keeps the many steps of the reader readable.
type xmlError struct {
	at   int
	text string
}

// entity is a name for a text, declared in the DOCTYPE.
type entity struct {
	text      string
	external  bool    // in another file, which nobody opens
	unparsed  bool    // no text, such as a picture
	open      bool    // it is read at the moment
	inContent checked // an attribute must not contain the same as an element
	inValue   checked
}

// checked entities are not read a second time, because they can contain each other many times.
type checked struct {
	done bool
	size int // with everything that is inside
}

type xmlReader struct {
	text       string
	at         int
	offset     int // the place in the file of the entity that is read. -1: the file itself
	total      int // size of the file
	expanded   int // bytes that came from entities
	depth      int // of entities
	entities   map[string]*entity
	standalone bool
	incomplete bool            // not all declarations are known, for example because they are in another file
	defaults   bool            // there can be attributes that the file itself does not show
	bound      map[string]int  // prefixes of namespaces, with the number of open elements that declare them
	letters    map[string]bool // what isNameOf has found out
}

func wrongXML(_ string, data []byte) (found *mistake, err error) {
	text, known, wrong := decodeXML(data)
	if !known {
		return nil, nil
	}
	if wrong != nil {
		return &mistake{lineInXML(text, wrong.at), wrong.text}, nil
	}
	defer func() {
		if stopped := recover(); stopped != nil {
			reason, ours := stopped.(xmlError)
			if !ours {
				panic(stopped)
			}
			found = &mistake{lineInXML(text, reason.at), reason.text}
		}
	}()
	r := &xmlReader{text: text, offset: -1, total: len(text), entities: map[string]*entity{}, bound: map[string]int{}, letters: map[string]bool{}}
	r.document()
	return nil, nil
}

func lineInXML(text string, at int) int {
	before := text[:min(at, len(text))]
	return 1 + strings.Count(before, "\n") + strings.Count(before, "\r") - strings.Count(before, "\r\n")
}

// Encoding --------------------------------------------------------------------

var (
	declaration = regexp.MustCompile(`^<\?xml[ \t\r\n]+version[ \t\r\n]*=[ \t\r\n]*(?:"1\.\d+"|'1\.\d+')` +
		`(?:[ \t\r\n]+encoding[ \t\r\n]*=[ \t\r\n]*(?:"([A-Za-z][0-9A-Za-z._-]*)"|'([A-Za-z][0-9A-Za-z._-]*)'))?` +
		`(?:[ \t\r\n]+standalone[ \t\r\n]*=[ \t\r\n]*(?:"(?:yes|no)"|'(?:yes|no)'))?[ \t\r\n]*\?>`)
	standalone = regexp.MustCompile(`standalone[ \t\r\n]*=[ \t\r\n]*["']yes["']`)
	publicID   = regexp.MustCompile(`^[-0-9A-Za-z \r\n'()+,./:=?;!*#@$_%]*$`)
	oneByte    = regexp.MustCompile(`^(?:iso_?8859_\d+|latin_?\d+|l\d|(?:windows_?|cp)(?:125\d|437|8[56]\d|874)|koi8_[rtu]|` +
		`mac_?(?:roman|cyrillic|greek|latin2|turkish|iceland))$`)
)

// decodeXML gives UTF-8. known: this encoding can be checked. Of most encodings with one byte per character, the bytes
// that are not ASCII become any letter, because only lines count.
func decodeXML(data []byte) (text string, known bool, wrong *xmlError) {
	isWide := true
	switch {
	case bytes.HasPrefix(data, []byte("\xfe\xff")):
		text = utf16Text(data[2:], true)
	case bytes.HasPrefix(data, []byte("\xff\xfe")):
		text = utf16Text(data[2:], false)
	case len(data) > 1 && data[0] == 0:
		text = utf16Text(data, true)
	case len(data) > 1 && data[1] == 0:
		text = utf16Text(data, false)
	default:
		text, isWide = string(bytes.TrimPrefix(data, []byte("\ufeff"))), false
	}
	match := declaration.FindStringSubmatchIndex(text)
	if match == nil {
		if strings.HasPrefix(text, "<?xml") && len(text) > 5 && strings.IndexByte(blanks, text[5]) >= 0 {
			if !strings.Contains(text, "?>") {
				return text, true, &xmlError{0, notClosed}
			}
			return text, true, &xmlError{0, "XML declaration not well-formed"}
		}
		return text, true, nil
	}
	from := max(match[2], match[4])
	if from < 0 {
		return text, true, nil
	}
	name := strings.ToLower(text[from:max(match[3], match[5])])
	needsWide := name == "utf-16" || name == "utf-16be" || name == "utf-16le"
	isNarrow := name == "utf-8" || name == "iso-8859-1" || name == "us-ascii"
	switch plain := strings.ReplaceAll(name, "-", "_"); {
	case isWide && isNarrow, !isWide && needsWide:
		return text, true, &xmlError{from, "encoding specified in XML declaration is incorrect"}
	case isWide && needsWide, name == "utf-8":
		return text, true, nil
	case isWide:
		return "", false, nil
	case name == "us-ascii", plain == "ascii", plain == "utf8", plain == "utf_8", plain == "utf", plain == "utf_":
		// Only the official name of UTF-8 gives more than ASCII.
		return eightBit(text, "\xff"), true, nil
	case name == "iso-8859-1":
		return latinText(text), true, nil
	case oneByte.MatchString(plain):
		return eightBit(text, "é"), true, nil
	}
	return "", false, nil
}

func eightBit(text, high string) string {
	var out strings.Builder
	for _, one := range []byte(text) {
		if one < 0x80 {
			out.WriteByte(one)
		} else {
			out.WriteString(high)
		}
	}
	return out.String()
}

func latinText(text string) string {
	out := make([]rune, len(text))
	for i, one := range []byte(text) {
		out[i] = rune(one)
	}
	return string(out)
}

func utf16Text(data []byte, big bool) string {
	text, broken := wide(data, 0, 2, big)
	if broken >= 0 { // half a character at the end
		text, _ = wide(data[:broken], 0, 2, big)
		text += "\xff"
	}
	return text
}

// Characters ------------------------------------------------------------------

func (r *xmlReader) fail(at int, text string) {
	if r.offset >= 0 {
		at = r.offset
	}
	panic(xmlError{at, text})
}

func (r *xmlReader) invalid() { r.fail(r.at, badToken) }

func (r *xmlReader) starts(text string) bool { return strings.HasPrefix(r.text[r.at:], text) }

// peek gives the next byte. token is where the element begins that must not end here.
func (r *xmlReader) peek(token int) byte {
	if r.at >= len(r.text) {
		r.fail(token, notClosed)
	}
	return r.text[r.at]
}

func (r *xmlReader) blank() bool {
	from := r.at
	for r.at < len(r.text) && strings.IndexByte(blanks, r.text[r.at]) >= 0 {
		r.at++
	}
	return r.at > from
}

// expect one character, after blanks that may be missing.
func (r *xmlReader) expect(one byte, token int) {
	r.blank()
	r.expectNow(one, token)
}

func (r *xmlReader) expectNow(one byte, token int) {
	if r.peek(token) != one {
		r.invalid()
	}
	r.at++
}

// character goes on by one that XML allows.
func (r *xmlReader) character(token int) {
	if one := r.text[r.at]; one < utf8.RuneSelf {
		if one < 0x20 && strings.IndexByte(blanks, one) < 0 {
			r.invalid()
		}
		r.at++
		return
	}
	found, size := utf8.DecodeRuneInString(r.text[r.at:])
	if found == utf8.RuneError && size == 1 {
		if !utf8.FullRuneInString(r.text[r.at:]) {
			r.fail(token, "partial character")
		}
		r.invalid()
	}
	if found == 0xFFFE || found == 0xFFFF {
		r.invalid()
	}
	r.at += size
}

// until goes behind the next place of end.
func (r *xmlReader) until(end string, token int, problem string) {
	for !r.starts(end) {
		if r.at >= len(r.text) {
			r.fail(token, problem)
		}
		r.character(token)
	}
	r.at += len(end)
}

// name of an element, an attribute or anything else. colons: how many it may have.
func (r *xmlReader) name(token, colons int) string {
	from, start := r.at, true
	for {
		one := r.peek(token)
		switch {
		case one >= 'a' && one <= 'z', one >= 'A' && one <= 'Z', one == '_':
		case !start && (one >= '0' && one <= '9' || one == '-' || one == '.'):
		case one >= utf8.RuneSelf:
			before := r.at
			r.character(token)
			if !r.isNameOf(r.text[before:r.at], start) {
				r.at = before
				if start {
					r.invalid()
				}
				return r.text[from:r.at]
			}
			start = false
			continue
		case one == ':' && !start && colons != 0:
			colons--
			start = true
			r.at++
			continue
		default:
			if start || one == ':' {
				r.invalid()
			}
			return r.text[from:r.at]
		}
		start = false
		r.at++
	}
}

// isNameOf asks the standard library whether a character can begin a name, or go on with it. Its table is not exported.
func (r *xmlReader) isNameOf(one string, start bool) bool {
	if !start {
		one = "a" + one
	}
	known, asked := r.letters[one]
	if !asked {
		found, err := xml.NewDecoder(strings.NewReader("<" + one + ">")).RawToken()
		element, ok := found.(xml.StartElement)
		known = err == nil && ok && element.Name.Local == one
		r.letters[one] = known
	}
	return known
}

// Document --------------------------------------------------------------------

func (r *xmlReader) document() {
	if match := declaration.FindString(r.text); match != "" {
		r.at = len(match)
		r.standalone = standalone.MatchString(match)
	}
	doctype := false
	for {
		r.blank()
		token := r.at
		if r.at == len(r.text) {
			r.fail(r.at, noElement)
		}
		switch {
		case r.misc():
		case r.starts("<!DOCTYPE"):
			if doctype {
				r.fail(token, "syntax error")
			}
			doctype = true
			r.doctype()
		case r.starts("<!"):
			r.fail(token, "syntax error")
		case r.starts("<"):
			r.content()
			r.epilog()
			return
		case r.starts("&"):
			r.invalid()
		default:
			r.character(token)
			r.fail(token, "syntax error")
		}
	}
}

// misc is a comment or an instruction for a program.
func (r *xmlReader) misc() bool {
	token := r.at
	switch {
	case r.starts("<!--"):
		r.at += 4
		r.until("--", token, notClosed)
		if r.peek(token) != '>' {
			r.invalid()
		}
		r.at++
	case r.starts("<?"):
		r.at += 2
		switch name := r.name(token, 0); {
		case name == "xml":
			r.fail(token, "XML or text declaration not at start of entity")
		case strings.EqualFold(name, "xml"):
			r.invalid()
		}
		if !r.blank() && (r.peek(token) != '?' || r.at+1 < len(r.text) && !r.starts("?>")) {
			r.invalid()
		}
		r.until("?>", token, notClosed)
	default:
		return false
	}
	return true
}

func (r *xmlReader) epilog() {
	for {
		r.blank()
		if r.at == len(r.text) {
			return
		}
		if token := r.at; !r.misc() {
			if !r.starts("<") {
				r.character(token)
			}
			r.fail(token, "junk after document element")
		}
	}
}

// content reads one element with everything inside, or the whole text of an entity.
func (r *xmlReader) content() {
	type level struct {
		name  string
		bound []string
	}
	var levels []level
	for {
		token := r.at
		switch {
		case r.at == len(r.text):
			if r.offset < 0 {
				r.fail(token, noElement)
			} else if len(levels) > 0 {
				r.fail(token, "asynchronous entity")
			}
			return
		case r.misc():
		case r.starts("<![CDATA["):
			r.at += 9
			r.until("]]>", len(r.text), "unclosed CDATA section")
		case r.starts("</"):
			r.at += 2
			name := r.name(token, -1)
			r.expect('>', token)
			if len(levels) == 0 {
				r.fail(token, "asynchronous entity")
			}
			last := levels[len(levels)-1]
			if name != last.name {
				r.fail(token, "mismatched tag")
			}
			r.release(last.bound)
			levels = levels[:len(levels)-1]
		case r.starts("<"):
			if name, bound, closed := r.element(); closed {
				r.release(bound)
			} else {
				levels = append(levels, level{name, bound})
			}
		case r.starts("&"):
			r.reference(false)
		case r.starts("]]>"):
			r.invalid()
		default:
			r.character(token)
		}
		if len(levels) == 0 && r.offset < 0 {
			return
		}
	}
}

func (r *xmlReader) release(prefixes []string) {
	for _, one := range prefixes {
		r.bound[one]--
	}
}

// element reads the first tag, with the prefixes that it declares. closed: there is no other tag.
func (r *xmlReader) element() (name string, bound []string, closed bool) {
	token := r.at
	r.at++
	if r.peek(token) == '!' { // neither a comment nor CDATA, which are done before
		r.at++
		if r.peek(token) == '-' || r.text[r.at] == '[' {
			r.at++
			r.peek(token)
		}
		r.invalid()
	}
	name = r.name(token, 1)
	seen, prefixed := map[string]bool{}, []string{name}
	for {
		separated := r.blank()
		if one := r.peek(token); one == '/' || one == '>' {
			if closed = one == '/'; closed {
				r.at++
			}
			r.expectNow('>', token)
			for _, one := range prefixed {
				r.needPrefix(one, token)
			}
			return name, bound, closed
		}
		if !separated {
			r.invalid()
		}
		place := r.at
		attribute := r.name(token, 1)
		r.expect('=', token)
		r.blank()
		value := r.value(token)
		if seen[attribute] {
			r.fail(place, "duplicate attribute")
		}
		seen[attribute] = true
		prefix, declares := strings.CutPrefix(attribute, "xmlns:")
		if !declares && attribute != "xmlns" {
			prefixed = append(prefixed, attribute)
			continue
		}
		if problem := wrongSpace(prefix, value, declares); problem != "" {
			r.fail(token, problem)
		}
		if declares {
			bound = append(bound, prefix)
			r.bound[prefix]++
		}
	}
}

// wrongSpace says what is not allowed in the declaration of a namespace.
func wrongSpace(prefix, value string, hasPrefix bool) string {
	switch {
	case hasPrefix && prefix == "xmlns":
		return "reserved prefix (xmlns) must not be declared or undeclared"
	case hasPrefix && prefix == "xml" && value != xmlNamespace:
		return "reserved prefix (xml) must not be undeclared or bound to another namespace name"
	case hasPrefix && value == "":
		return "must not undeclare prefix"
	case prefix != "xml" && value == xmlNamespace, value == xmlnsNamespace:
		return "prefix must not be bound to one of the reserved namespace names"
	case strings.ContainsAny(value, blanks): // not in any address
		return "syntax error"
	}
	return ""
}

func (r *xmlReader) needPrefix(name string, token int) {
	if prefix, _, has := strings.Cut(name, ":"); has && prefix != "xml" && r.bound[prefix] == 0 && !r.defaults {
		r.fail(token, "unbound prefix")
	}
}

// value of an attribute, as it is written.
func (r *xmlReader) value(token int) string {
	end := r.peek(token)
	if end != '"' && end != '\'' {
		r.invalid()
	}
	r.at++
	from := r.at
	for r.peek(token) != end {
		r.valuePart(token)
	}
	r.at++
	return r.text[from : r.at-1]
}

func (r *xmlReader) valuePart(token int) {
	switch r.text[r.at] {
	case '<':
		r.invalid()
	case '&':
		r.reference(true)
	default:
		r.character(token)
	}
}

// References ------------------------------------------------------------------

// referenceTo reads a reference. It gives the name of an entity, or a character.
func (r *xmlReader) referenceTo(token int) (name string, character rune) {
	r.at++
	if r.peek(token) != '#' {
		name = r.name(token, 0)
		r.expectNow(';', token)
		return name, 0
	}
	r.at++
	base, digits := rune(10), "0123456789"
	if r.peek(token) == 'x' {
		r.at++
		base, digits = 16, "0123456789abcdef"
	}
	for from := r.at; r.peek(token) != ';' || r.at == from; r.at++ {
		one := r.text[r.at]
		if one >= 'A' && one <= 'F' {
			one += 'a' - 'A'
		}
		digit := strings.IndexByte(digits, one)
		if digit < 0 {
			r.invalid()
		}
		character = min(character*base+rune(digit), utf8.MaxRune+1)
	}
	r.at++
	if !utf8.ValidRune(character) || character < 0x20 && !strings.ContainsRune(blanks, character) || character == 0xFFFE || character == 0xFFFF {
		r.fail(token, "reference to invalid character number")
	}
	return "", character
}

func (r *xmlReader) reference(inValue bool) {
	token := r.at
	name, _ := r.referenceTo(token)
	switch name {
	case "", "lt", "gt", "amp", "quot", "apos":
		return
	}
	known := r.entities[name]
	switch {
	case known == nil && r.incomplete:
	case known == nil:
		r.fail(token, "undefined entity")
	case known.open:
		r.fail(token, "recursive entity reference")
	case known.unparsed:
		r.fail(token, "reference to binary entity")
	case known.external && inValue:
		r.fail(token, "reference to external entity in attribute")
	case !known.external:
		r.expand(known, token, inValue)
	}
}

// expand reads the text of an entity in the place of its reference.
func (r *xmlReader) expand(one *entity, token int, inValue bool) {
	result := &one.inContent
	if inValue {
		result = &one.inValue
	}
	if !result.done {
		outer := *r
		if r.depth++; r.depth > maxEntities {
			r.fail(token, "entities nested too deeply")
		}
		if r.offset < 0 {
			r.offset = token
		}
		r.text, r.at, r.expanded, one.open = one.text, 0, 0, true
		if inValue {
			for r.at < len(r.text) {
				r.valuePart(r.at)
			}
		} else {
			r.content()
		}
		one.open = false
		*result = checked{true, len(one.text) + r.expanded}
		r.text, r.at, r.expanded, r.offset, r.depth = outer.text, outer.at, outer.expanded, outer.offset, outer.depth
	}
	r.expanded += result.size
	if r.expanded > freeExpansion && r.expanded/r.total >= maxExpansion {
		r.fail(token, "limit on input amplification factor (from DTD and entities) breached")
	}
}

// DOCTYPE ---------------------------------------------------------------------

// next gives the next byte of a declaration, after blanks.
func (r *xmlReader) next() byte {
	r.blank()
	return r.within()
}

func (r *xmlReader) within() byte {
	if r.at >= len(r.text) {
		r.fail(r.at, noElement)
	}
	return r.text[r.at]
}

func (r *xmlReader) syntax() { r.fail(r.at, "syntax error") }

// keyword of a declaration, with the blanks behind it.
func (r *xmlReader) keyword(text string) bool {
	if !r.starts(text) {
		return false
	}
	r.at += len(text)
	if r.within(); !r.blank() {
		r.invalid()
	}
	return true
}

func (r *xmlReader) doctype() {
	r.keyword("<!DOCTYPE")
	r.within()
	r.name(r.at, 1)
	if r.next(); r.source() {
		r.incomplete = !r.standalone
	}
	if r.next() == '[' {
		r.at++
		for r.next() != ']' {
			r.declaration()
		}
		r.at++
	}
	if r.next() != '>' {
		r.syntax()
	}
	r.at++
}

// source is the place of another file.
func (r *xmlReader) source() bool {
	switch {
	case r.keyword("SYSTEM"):
	case r.keyword("PUBLIC"):
		if token := r.at; !publicID.MatchString(r.literal()) {
			r.fail(token, "illegal character(s) in public id")
		}
		if r.within(); !r.blank() {
			r.invalid()
		}
	default:
		return false
	}
	r.literal()
	return true
}

func (r *xmlReader) literal() string {
	end := r.next()
	if end != '"' && end != '\'' {
		r.syntax()
	}
	token := r.at
	r.at++
	r.until(string(end), token, notClosed)
	return r.text[token+1 : r.at-1]
}

func (r *xmlReader) declaration() {
	switch {
	case r.misc():
	case r.starts("%"):
		token := r.at
		r.at++
		r.name(token, 0)
		r.expectNow(';', token)
		r.incomplete = !r.standalone
	case r.keyword("<!ENTITY"):
		r.entity()
	case r.keyword("<!ATTLIST"):
		r.defaults = true
		r.skipDeclaration()
	case r.keyword("<!ELEMENT"), r.keyword("<!NOTATION"):
		r.skipDeclaration()
	default:
		r.syntax()
	}
}

// skipDeclaration only makes sure that there is an end. What it says does not matter for the rest.
func (r *xmlReader) skipDeclaration() {
	for {
		switch r.next() {
		case '"', '\'':
			r.literal()
		case '<':
			r.syntax()
		case '&':
			r.invalid()
		case '>':
			r.at++
			return
		default:
			r.character(r.at)
		}
	}
}

func (r *xmlReader) entity() {
	parameter := r.next() == '%'
	if parameter {
		if r.at++; !r.blank() {
			r.invalid()
		}
		r.within()
	}
	name := r.name(r.at, 0)
	r.next()
	made := &entity{external: r.source()}
	if made.external {
		if r.next() == 'N' && !parameter && r.keyword("NDATA") {
			r.name(r.at, 0)
			made.unparsed = true
		}
	} else {
		made.text = r.replacement()
	}
	if r.next() != '>' {
		r.syntax()
	}
	r.at++
	if !parameter && r.entities[name] == nil { // the first declaration counts
		r.entities[name] = made
	}
}

// replacement is the value of an entity, in which the characters that are written as numbers are already replaced.
func (r *xmlReader) replacement() string {
	from := r.at
	r.literal()
	after := r.at
	var out strings.Builder
	for r.at = from + 1; r.at < after-1; {
		start := r.at
		switch r.text[r.at] {
		case '%':
			r.at++
			r.name(from, 0)
			r.expectNow(';', from)
			r.fail(start, "illegal parameter entity reference")
		case '&':
			if _, character := r.referenceTo(start); character != 0 {
				out.WriteRune(character)
				continue
			}
		default:
			r.character(from)
		}
		out.WriteString(r.text[start:r.at])
	}
	r.at = after
	return out.String()
}

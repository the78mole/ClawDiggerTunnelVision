package analysers

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

// Checks whether JSON, YAML and XML files can be read at all. Nothing is expanded or loaded: YAML aliases stay unresolved,
// and no external entity of an XML file is opened.

// mistake is the first error of a file.
type mistake struct {
	line int
	text string
}

func (m *mistake) print(file string, to io.Writer) error {
	_, err := fmt.Fprintf(to, "{\"file\": %s, \"line\": %d, \"text\": %s}\n", quote(file), m.line, quote(m.text))
	return err
}

// dataFiles by their ending. An error is a limit of ours, not a mistake in the file.
var dataFiles = map[string]func(file string, data []byte) (*mistake, error){
	".json": wrongJSON, ".jsonc": wrongJSON, ".yml": wrongYAML, ".yaml": wrongYAML,
	".xml": wrongXML, ".svg": wrongXML, ".xsd": wrongXML, ".xsl": wrongXML, ".xslt": wrongXML,
}

func checkSyntax(file string, data []byte, to io.Writer) error {
	check, known := dataFiles[ending(file)]
	if !known {
		return errors.New("no kind of data that is known")
	}
	found, err := check(file, data)
	if err != nil || found == nil || isTemplate(data) {
		return err
	}
	return found.print(file, to)
}

// lenient programs accept a comma after the last element.
var lenient = regexp.MustCompile(`(?:^|/)(?:\.vscode/[^/]+|[tj]sconfig[^/]*|\.?devcontainer|\.eslintrc|\.swcrc)\.json$|\.jsonc$`)

func wrongJSON(file string, data []byte) (*mistake, error) {
	text, broken := decodeJSON(data)
	if broken >= 0 {
		return &mistake{bytes.Count(data[:broken], []byte("\n")) + 1, "not a valid text encoding"}, nil
	}
	_, first := readJSON(text)
	if first == nil || first.tooDeep || first.tooLong {
		return first.mistake()
	}
	text = snapshot.Decode(bytes.TrimPrefix(data, []byte("\ufeff")))
	// A file with comments is meant for a program that allows them, and mostly such a program also allows a comma after the
	// last element.
	plain := withoutComments(text)
	if plain == text && !lenient.MatchString(file) {
		return first.mistake()
	}
	_, err := readJSON(withoutLastCommas(plain))
	return err.mistake()
}

func (e *jsonError) mistake() (*mistake, error) {
	switch {
	case e == nil:
		return nil, nil
	case e.tooDeep:
		return &mistake{1, e.what}, nil
	case e.tooLong:
		return nil, e
	}
	return &mistake{e.line(), e.what}, nil
}

// decodeJSON finds out the encoding by the first bytes (RFC 4627, section 3), and gives UTF-8. broken is the place of the
// first bytes that are no text, or -1.
func decodeJSON(data []byte) (text string, broken int) {
	zero := func(at int) bool { return data[at] == 0 }
	starts := func(mark string) bool { return bytes.HasPrefix(data, []byte(mark)) }
	switch size := len(data); {
	case starts("\x00\x00\xfe\xff"):
		return wide(data, 4, 4, true)
	case starts("\xff\xfe\x00\x00"):
		return wide(data, 4, 4, false)
	case starts("\xfe\xff"):
		return wide(data, 2, 2, true)
	case starts("\xff\xfe"):
		return wide(data, 2, 2, false)
	case starts("\ufeff"):
		if broken = notUTF8(data[3:]); broken >= 0 {
			broken += 3
		}
		return string(data[3:]), broken
	case size >= 4 && zero(0) && zero(1):
		return wide(data, 0, 4, true)
	case size >= 4 && !zero(0) && zero(1) && zero(2) && zero(3):
		return wide(data, 0, 4, false)
	case (size >= 4 || size == 2) && zero(0):
		return wide(data, 0, 2, true)
	case (size >= 4 || size == 2) && zero(1):
		return wide(data, 0, 2, false)
	}
	return string(data), notUTF8(data)
}

// notUTF8 accepts single surrogates, which JSON can also have as an escape.
func notUTF8(data []byte) int {
	for at := 0; at < len(data); {
		r, size := utf8.DecodeRune(data[at:])
		if r == utf8.RuneError && size == 1 {
			if size = 3; len(data) < at+3 || data[at] != 0xED || data[at+1] < 0xA0 || data[at+1] > 0xBF || data[at+2]&0xC0 != 0x80 {
				return at
			}
		}
		at += size
	}
	return -1
}

// wide reads UTF-16 or UTF-32 from a place on. size is the number of bytes of one unit.
func wide(data []byte, from, size int, big bool) (text string, broken int) {
	unit := func(at int) (found rune) {
		for i := range size {
			one := data[at+i]
			if !big {
				one = data[at+size-1-i]
			}
			found = found<<8 | rune(one)
		}
		return found
	}
	var out strings.Builder
	for at := from; at < len(data); at += size {
		if at+size > len(data) {
			return "", at
		}
		r := unit(at)
		if size == 2 && r >= 0xD800 && r < 0xDC00 && at+4 <= len(data) {
			if low := unit(at + 2); low >= 0xDC00 && low < 0xE000 {
				r = 0x10000 + (r-0xD800)<<10 + low - 0xDC00
				at += 2
			}
		}
		if r < 0 || r > utf8.MaxRune {
			return "", at
		}
		out.WriteRune(r) // a single surrogate becomes another character, which JSON allows at the same places
	}
	return out.String(), -1
}

// quoted gives the end of the string that begins at a quotation mark, or where it turns out to be none.
func quoted(text string, at int) (end int, ok bool) {
	for at++; at < len(text); at++ {
		switch text[at] {
		case '"':
			return at + 1, true
		case '\n':
			return at, false
		case '\\':
			at++
		}
	}
	return len(text), false
}

// outside of strings, change gets every position, and gives how many characters it has done. Nothing is read twice: inside
// of a string without an end, a quotation mark only follows a backslash, so that no other string begins there.
func outside(text string, change func(at int, out []byte) int) string {
	out := []byte(text)
	open := 0
	for at := 0; at < len(text); {
		if text[at] == '"' && at >= open {
			end, ok := quoted(text, at)
			if ok {
				at = end
				continue
			}
			open = end
		}
		at += max(1, change(at, out))
	}
	return string(out)
}

// withoutComments puts spaces there, so that every line number stays.
func withoutComments(text string) string {
	endless := false // there is no end of a comment any more
	return outside(text, func(at int, out []byte) int {
		rest := text[at:]
		size := 0
		if strings.HasPrefix(rest, "//") {
			if size = strings.IndexByte(rest, '\n'); size < 0 {
				size = len(rest)
			}
		} else if strings.HasPrefix(rest, "/*") && !endless {
			end := strings.Index(rest[2:], "*/")
			if endless = end < 0; !endless {
				size = end + 4
			}
		}
		for i := range size {
			if out[at+i] != '\n' {
				out[at+i] = ' '
			}
		}
		return size
	})
}

func withoutLastCommas(text string) string {
	return outside(text, func(at int, out []byte) int {
		if text[at] != ',' {
			return 1
		}
		rest := strings.TrimLeftFunc(text[at+1:], characters.IsSpace)
		if rest != "" && (rest[0] == '}' || rest[0] == ']') {
			out[at] = ' '
		}
		return len(text) - at - len(rest)
	})
}

// YAML ------------------------------------------------------------------------

// unknownAlias is an error of the library, but the names that a file uses are not checked here. Another program can know more.
const unknownAlias = "yaml: unknown anchor "

// alias of a value with a name.
var alias = regexp.MustCompile(`\*[0-9A-Za-z_-]+`)

// lineInText is at the start of most errors of the library. It is another line than the one where the error is.
var lineInText = regexp.MustCompile(`^yaml: (?:line \d+: )?`)

func wrongYAML(_ string, data []byte) (*mistake, error) {
	if text, broken := "", 0; bytes.HasPrefix(data, []byte("\xfe\xff")) || bytes.HasPrefix(data, []byte("\xff\xfe")) {
		if text, broken = wide(data, 2, 2, data[0] == 0xFE); broken < 0 {
			data = []byte(text)
		}
	}
	data = sameVersion(data)
	found := readYAML(data)
	if found.unknown {
		// A word of the same length can stand wherever an alias can.
		data = alias.ReplaceAllFunc(data, func(name []byte) []byte { return append([]byte{'x'}, name[1:]...) })
		found = readYAML(data)
	}
	if found.mistake != nil && strings.HasPrefix(found.text, "did not find expected ',' or ") {
		data = withoutQuestions(data)
		found = readYAML(data)
	}
	if found.mistake == nil || found.kind != scannerError {
		return found.mistake, nil
	}
	// To find comments, the library looks ahead. So it can notice a word that is wrong in itself before one that stands in
	// the wrong place further up.
	if first := readYAML(linesBefore(data, found.at)); first.mistake != nil && first.kind == parserError && first.line < found.line {
		return first.mistake, nil
	}
	return found.mistake, nil
}

var newerVersion = regexp.MustCompile(`(?m)^(%YAML[ \t]+1\.)2`)

// sameVersion makes YAML 1.1 of 1.2. The library reads both, but only accepts the number of one.
func sameVersion(data []byte) []byte { return newerVersion.ReplaceAll(data, []byte("${1}1")) }

// withoutQuestions puts a letter in the place of a question mark inside of a word or at its end, such as in an address. In
// brackets, the library takes each of them for the start of a name, which the standard only allows at the start of a word.
func withoutQuestions(data []byte) []byte {
	data = bytes.Clone(data)
	for at := 1; at < len(data); at++ {
		if data[at] == '?' && bytes.IndexByte([]byte(" \t\r\n,[]{}?"), data[at-1]) < 0 {
			data[at] = 'x'
		}
	}
	return data
}

// linesBefore a place, which counts characters.
func linesBefore(data []byte, place int) []byte {
	at := 0
	for ; place > 0 && at < len(data); place-- {
		_, size := utf8.DecodeRune(data[at:])
		at += size
	}
	return data[:bytes.LastIndexAny(data[:at], "\r\n")+1]
}

// wrongInYAML is what the library says about a file. Without a mistake, everything is fine.
type wrongInYAML struct {
	*mistake
	at      int
	kind    int
	unknown bool // it uses a name that it does not declare
}

// Kinds of errors, as the library numbers them.
const (
	scannerError = 3 // a word that is wrong in itself
	parserError  = 4 // a word in the wrong place
)

// readYAML reads all documents of a file.
func readYAML(data []byte) wrongInYAML {
	reader := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var document yaml.Node
		switch err := reader.Decode(&document); {
		case errors.Is(err, io.EOF):
			return wrongInYAML{}
		case err != nil && strings.HasPrefix(err.Error(), unknownAlias):
			return wrongInYAML{unknown: true}
		case err != nil:
			text := err.Error()
			return wrongInYAML{&mistake{1 + stateOf(reader, "problem_mark", "line"), text[len(lineInText.FindString(text)):]},
				stateOf(reader, "problem_mark", "index"), stateOf(reader, "error"), false}
		}
	}
}

// stateOf gives a number out of the library, which does not export it. The text of its errors names another line, mostly the
// one where the broken element begins. TestPlaceInYAML fails if a new version of the library has other names. Then this gives
// 0, and every error would be in line 1.
func stateOf(reader *yaml.Decoder, names ...string) int {
	state := reflect.ValueOf(reader)
	for _, name := range append([]string{"parser", "parser"}, names...) {
		if state.Kind() == reflect.Pointer {
			state = state.Elem()
		}
		if state.Kind() != reflect.Struct {
			return 0
		}
		state = state.FieldByName(name)
	}
	if !state.IsValid() || !state.CanInt() {
		return 0
	}
	return int(state.Int())
}

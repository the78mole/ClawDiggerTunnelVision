package analysers

import (
	"cmp"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/report"
)

// What the programs of the analysers print. All of it can be wrong: a file of a stranger can have taken the program over.

// maxRows are more than the answer of a job may have bytes for.
const maxRows = 1_000_000

// rows collects the messages of one analyser.
type rows struct {
	source []string // names of the folder with the files
	found  []Row
}

// add a message. The values are as they came out of the JSON.
func (r *rows) add(file, line, rule, text any) error {
	name, ok := file.(string)
	if !ok {
		return unexpected("TypeError argument should be a str or an os.PathLike object where __fspath__ returns a str, not '%s'", kind(file))
	}
	at, err := lineOf(line)
	if err != nil {
		return err
	}
	ruleText, err := textOf(rule)
	if err != nil {
		return err
	}
	message, err := textOf(text)
	if err != nil {
		return err
	}
	if len(r.found) == maxRows {
		return &OutputError{"too many messages"}
	}
	r.found = append(r.found, Row{relative(name, r.source), at, ruleText, message})
	return nil
}

func unexpected(format string, values ...any) error {
	return &OutputError{"unexpected output: " + fmt.Sprintf(format, values...)}
}

// kind is the name of a type, for messages.
func kind(value any) string {
	switch value := value.(type) {
	case nil:
		return "NoneType"
	case bool:
		return "bool"
	case number:
		if value.whole() {
			return "int"
		}
		return "float"
	case string:
		return "str"
	case []any:
		return "list"
	}
	return "dict"
}

// get follows the keys.
func get(value any, keys ...string) (any, error) {
	for _, key := range keys {
		switch from := value.(type) {
		case map[string]any:
			found, ok := from[key]
			if !ok {
				return nil, unexpected("KeyError '%s'", key)
			}
			value = found
		case string:
			return nil, unexpected("TypeError string indices must be integers, not 'str'")
		case []any:
			return nil, unexpected("TypeError list indices must be integers or slices, not str")
		default:
			return nil, unexpected("TypeError '%s' object is not subscriptable", kind(value))
		}
	}
	return value, nil
}

// getAll values of an object, in this order.
func getAll(value any, keys ...string) ([]any, error) {
	found := make([]any, len(keys))
	for i, key := range keys {
		var err error
		if found[i], err = get(value, key); err != nil {
			return nil, err
		}
	}
	return found, nil
}

// maybe gives other if the object does not have the key.
func maybe(value any, key string, other any) (any, error) {
	from, ok := value.(map[string]any)
	if !ok {
		return nil, &OutputError{fmt.Sprintf("AttributeError: '%s' object has no attribute 'get'", kind(value))}
	}
	if found, ok := from[key]; ok {
		return found, nil
	}
	return other, nil
}

func each(value any) ([]any, error) {
	switch value := value.(type) {
	case []any:
		return value, nil
	case map[string]any:
		if len(value) == 0 {
			return nil, nil
		}
		return []any{"a name"}, nil // no object, which the caller notices
	case string:
		if value == "" {
			return nil, nil
		}
		return []any{"a character"}, nil
	}
	return nil, unexpected("TypeError '%s' object is not iterable", kind(value))
}

// empty values are those that count as none.
func empty(value any) bool {
	switch value := value.(type) {
	case nil:
		return true
	case bool:
		return !value
	case string:
		return value == ""
	case number:
		size, err := strconv.ParseFloat(string(value), 64)
		return err == nil && size == 0
	case []any:
		return len(value) == 0
	case map[string]any:
		return len(value) == 0
	}
	return false
}

var digitsOnly = regexp.MustCompile(`^[+-]?\p{Nd}+$`)

func lineOf(value any) (int, error) {
	switch value := value.(type) {
	case bool:
		if value {
			return 1, nil
		}
		return 0, nil
	case number:
		return integer(value)
	case string:
		if text := characters.Strip(value); digitsOnly.MatchString(text) {
			return integer(number(ascii(text)))
		}
		return 0, &OutputError{"ValueError: invalid literal for int() with base 10: '" + characters.First(value, 100) + "'"}
	}
	return 0, unexpected("TypeError int() argument must be a string, a bytes-like object or a real number, not '%s'", kind(value))
}

// integer cuts off what follows the point.
func integer(value number) (int, error) {
	if value.whole() {
		if found, err := strconv.Atoi(string(value)); err == nil {
			return found, nil
		}
	} else if found, err := strconv.ParseFloat(string(value), 64); err == nil && math.Abs(found) < 1<<53 {
		return int(found), nil
	}
	return 0, unexpected("no number of a line: %s", characters.First(string(value), 50))
}

// ascii replaces the digits of other scripts.
func ascii(digits string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x80 || !unicode.Is(unicode.Nd, r) {
			return r
		}
		zero := r // the digits of a script stand together and in their order, in groups of ten
		for unicode.Is(unicode.Nd, zero-1) {
			zero--
		}
		return '0' + (r-zero)%10
	}, digits)
}

func textOf(value any) (string, error) {
	switch value := value.(type) {
	case string:
		return value, nil
	case nil:
		return "None", nil
	case bool:
		if value {
			return "True", nil
		}
		return "False", nil
	case number:
		if value.whole() && value != "-0" {
			return string(value), nil
		} else if value.whole() {
			return "0", nil
		}
	}
	return "", unexpected("TypeError '%s' object in the place of a text", kind(value))
}

func jsonOf(text string) (any, error) {
	if strings.HasPrefix(text, "\ufeff") {
		return nil, &OutputError{"unreadable output: a byte order mark"}
	}
	value, err := readJSON(text)
	if err != nil {
		return nil, &OutputError{"unreadable output: " + err.Error()}
	}
	return value, nil
}

// objects calls a function for every element of a list, which can be inside of an object.
func objects(text string, inside []string, one func(item any) error) error {
	value, err := jsonOf(text)
	if err != nil {
		return err
	}
	if value, err = get(value, inside...); err != nil {
		return err
	}
	items, err := each(value)
	if err != nil {
		return err
	}
	for _, item := range items {
		if err := one(item); err != nil {
			return err
		}
	}
	return nil
}

func ruff(out, _ string, to *rows) error {
	return objects(out, nil, func(item any) error {
		file, err := get(item, "filename")
		if err != nil {
			return err
		}
		line, err := get(item, "location", "row")
		if err != nil {
			return err
		}
		more, err := getAll(item, "code", "message")
		if err != nil {
			return err
		}
		if empty(more[0]) {
			more[0] = report.Syntax
		}
		return to.add(file, line, more[0], more[1])
	})
}

func shellcheck(out, _ string, to *rows) error {
	return objects(out, []string{"comments"}, func(item any) error {
		found, err := getAll(item, "file", "line", "code", "message")
		if err != nil {
			return err
		}
		code, err := textOf(found[2])
		if err != nil {
			return err
		}
		return to.add(found[0], found[1], "SC"+code, found[3])
	})
}

// plain is for output whose elements directly have what is needed.
func plain(file, line, rule, text string) parser {
	return func(out, _ string, to *rows) error {
		return objects(out, nil, func(item any) error {
			found, err := getAll(item, file, line, rule, text)
			if err != nil {
				return err
			}
			return to.add(found[0], found[1], found[2], found[3])
		})
	}
}

var (
	inScript = regexp.MustCompile(`(?s)^shellcheck reported issue in this script: (SC\p{Nd}+):(` + word + `+):(\p{Nd}+):\p{Nd}+: (.*)`)
	// literalBlock keeps the lines of a script as they are.
	literalBlock = regexp.MustCompile(`(?:^|` + notWord + `)run:` + space + `*\|[-+\p{Nd}]*` + space + `*(?:#.*)?$`)
)

func actionlint(out, _ string, to *rows) error {
	value, err := jsonOf(out)
	if err != nil {
		return err
	}
	if empty(value) {
		return nil
	}
	items, err := each(value)
	if err != nil {
		return err
	}
	for _, item := range items {
		found, err := getAll(item, "line", "kind", "message")
		if err != nil {
			return err
		}
		line, rule, message := found[0], found[1], found[2]
		if rule == "runner-label" { // New labels and those of own runners are unknown to actionlint.
			continue
		}
		text, ok := message.(string)
		if !ok {
			return unexpected("TypeError expected string or bytes-like object, got '%s'", kind(message))
		}
		if match := inScript.FindStringSubmatch(text); match != nil {
			if match[2] != "error" && match[2] != "warning" {
				continue
			}
			rule, message = match[1], match[4]
			if line, err = inside(item, line, match[3]); err != nil {
				return err
			}
		}
		file, err := get(item, "filepath")
		if err != nil {
			return err
		}
		if err := to.add(file, line, rule, message); err != nil {
			return err
		}
	}
	return nil
}

// inside gives the line of the file. actionlint names that of "run:", and the row counts inside the script.
func inside(item, line any, row string) (any, error) {
	snippet, err := maybe(item, "snippet", "")
	if err != nil {
		return nil, err
	}
	shown, ok := snippet.(string)
	if !ok {
		return nil, &OutputError{fmt.Sprintf("AttributeError: '%s' object has no attribute 'split'", kind(snippet))}
	}
	if first, _, _ := strings.Cut(shown, "\n"); !literalBlock.MatchString(first) {
		return line, nil
	}
	return plus(line, row)
}

func plus(line any, row string) (any, error) {
	if _, isText := line.(string); isText {
		return nil, unexpected("TypeError can only concatenate str (not \"int\") to str")
	}
	first, err := lineOf(line)
	if err != nil {
		return nil, err
	}
	more, err := integer(number(ascii(row)))
	if err != nil {
		return nil, err
	}
	return number(strconv.Itoa(first + more)), nil
}

func zizmor(out, _ string, to *rows) error {
	return objects(out, nil, func(item any) error {
		value, err := get(item, "locations")
		if err != nil {
			return err
		}
		locations, err := each(value)
		if err != nil {
			return err
		}
		for _, location := range locations {
			if err := zizmorPlace(item, location, to); err != nil {
				return err
			}
		}
		return nil
	})
}

func zizmorPlace(item, location any, to *rows) error {
	symbolic, err := get(location, "symbolic")
	if err != nil {
		return err
	}
	if role, err := maybe(symbolic, "kind", nil); err != nil || role != "Primary" {
		return err
	}
	path, err := get(symbolic, "key", "Local", "verbatim_path")
	if err != nil {
		return err
	}
	place, err := get(location, "concrete", "location")
	if err != nil {
		return err
	}
	first, last, err := between(place, "start_point", "end_point", "row")
	if err != nil {
		return err
	}
	for row := first; row <= last; row++ {
		more, err := getAll(item, "ident", "desc")
		if err != nil {
			return err
		}
		if err := to.add(path, number(strconv.Itoa(row+1)), more[0], more[1]); err != nil {
			return err
		}
	}
	return nil
}

// between gives two numbers of a place.
func between(place any, start, end, key string) (first, last int, err error) {
	for _, one := range []struct {
		name string
		to   *int
	}{{start, &first}, {end, &last}} {
		value, err := get(place, one.name, key)
		if err != nil {
			return 0, 0, err
		}
		if written, ok := value.(number); !ok || !written.whole() {
			return 0, 0, unexpected("TypeError '%s' object cannot be interpreted as an integer", kind(value))
		}
		if *one.to, err = lineOf(value); err != nil {
			return 0, 0, err
		}
	}
	return first, last, nil
}

func oxlint(out, _ string, to *rows) error {
	return objects(out, []string{"diagnostics"}, func(item any) error {
		value, err := get(item, "labels")
		if err != nil {
			return err
		}
		labels, ok := value.([]any)
		if !ok {
			return unexpected("TypeError '%s' object is not subscriptable", kind(value))
		}
		if len(labels) == 0 {
			return nil
		}
		file, err := get(item, "filename")
		if err != nil {
			return err
		}
		line, err := get(labels[0], "span", "line")
		if err != nil {
			return err
		}
		code, err := maybe(item, "code", "")
		if err != nil {
			return err
		}
		message, err := get(item, "message")
		if err != nil {
			return err
		}
		return to.add(file, line, code, message)
	})
}

func biome(out, _ string, to *rows) error {
	return objects(out, []string{"diagnostics"}, func(item any) error {
		found, err := getAll(item, "category", "location")
		if err != nil {
			return err
		}
		file, err := get(found[1], "path")
		if err != nil {
			return err
		}
		line, err := get(found[1], "start", "line")
		if err != nil {
			return err
		}
		message, err := get(item, "message")
		if err != nil {
			return err
		}
		if found[0] == "parse" {
			found[0] = report.Syntax
		}
		return to.add(file, line, found[0], message)
	})
}

// own programs print one object per line. An empty name of the key for the rule stands for a syntax error, and one for the
// text for the whole line.
func own(rule, text string) parser {
	return func(out, _ string, to *rows) error {
		for _, line := range splitLines(out) {
			item, err := jsonOf(line)
			if err != nil {
				return err
			}
			found, err := getAll(item, "file", "line")
			if err != nil {
				return err
			}
			var name, message any = report.Syntax, line
			if rule != "" {
				if name, err = get(item, rule); err != nil {
					return err
				}
			}
			if text != "" {
				if message, err = get(item, text); err != nil {
					return err
				}
			}
			if err := to.add(found[0], found[1], name, message); err != nil {
				return err
			}
		}
		return nil
	}
}

var (
	zshError      = regexp.MustCompile(`^(\./.+?):(\p{Nd}+): (.*)$`)
	cppcheckError = regexp.MustCompile(`^(.+?)\t(\p{Nd}+)\t(` + noSpace + `+)\t(.*)$`)
)

func zsh(_, problem string, to *rows) error {
	for _, line := range splitLines(problem) {
		if match := zshError.FindStringSubmatch(line); match != nil {
			if err := to.add(match[1], match[2], report.Syntax, match[3]); err != nil {
				return err
			}
		}
	}
	return nil
}

func cppcheck(_, problem string, to *rows) error {
	for _, line := range splitLines(problem) {
		if match := cppcheckError.FindStringSubmatch(line); match != nil {
			if err := to.add(match[1], match[2], match[3], match[4]); err != nil {
				return err
			}
		}
	}
	return nil
}

func astGrep(out, _ string, to *rows) error {
	type match struct {
		item        any
		file, rule  string
		first, last int
	}
	var all []match
	err := objects(out, nil, func(item any) error {
		found, err := getAll(item, "file", "range", "ruleId")
		if err != nil {
			return err
		}
		file, isFile := found[0].(string)
		if !isFile {
			return unexpected("TypeError a file is no text")
		}
		rule, err := textOf(found[2])
		if err != nil {
			return err
		}
		first, last, err := between(found[1], "start", "end", "line")
		all = append(all, match{item, file, rule, first, last})
		return err
	})
	if err != nil {
		return err
	}
	// The program gives its matches in another order every time.
	slices.SortStableFunc(all, func(a, b match) int {
		return cmp.Or(ComparePaths(a.file, b.file), cmp.Compare(a.first, b.first), ComparePaths(a.rule, b.rule))
	})
	for _, one := range all {
		message, err := get(one.item, "message")
		if err != nil {
			return err
		}
		text, ok := message.(string)
		if !ok {
			return unexpected("TypeError unsupported operand type(s) for +: '%s' and 'str'", kind(message))
		}
		if one.last > one.first {
			text += fmt.Sprintf(" (lines %d to %d)", one.first+1, one.last+1)
		}
		for line := one.first; line <= one.last; line++ {
			if err := to.add(one.file, number(strconv.Itoa(line+1)), one.rule, text); err != nil {
				return err
			}
		}
	}
	return nil
}

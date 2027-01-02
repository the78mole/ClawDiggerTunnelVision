package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/money"
)

// A check gets a node of the YAML file and gives its value, or an error with the line.
type check func(*yaml.Node) (any, error)

// block holds the values of a mapping by their names. What the file does not name is missing.
type block map[string]any

type setting struct {
	name  string
	check check
}

func fail(node *yaml.Node, format string, values ...any) error {
	return fmt.Errorf("line %d: %s", max(1, node.Line), fmt.Sprintf(format, values...))
}

// unknownError is about a name that another version may know.
type unknownError struct {
	node *yaml.Node
	text string
}

func (e *unknownError) Error() string { return e.text }

func unknown(node *yaml.Node, format string, values ...any) error {
	return &unknownError{node, fail(node, format, values...).Error()}
}

// Unknown is an entry in a settings file that this version does not know.
type Unknown struct {
	Line int
	Name string // such as "clean_code.colour" or "rules: cobol"
}

// IsAboutApprovals says whether it could forbid approvals. Then only a person approves.
func (u Unknown) IsAboutApprovals() bool { return aboutApproval.MatchString(u.Name) }

// MarshalJSON writes both in a list.
func (u Unknown) MarshalJSON() ([]byte, error) { return json.Marshal([]any{u.Line, u.Name}) }

const maxUnknown = 50

// read gives what check finds without the entries that it does not know, and these entries. exists is false for a file
// without any content.
func read(text string, check check) (found block, left []Unknown, exists bool, err error) {
	root, err := compose(text)
	if err != nil || root == nil {
		return nil, nil, false, err
	}
	left = []Unknown{}
	for {
		value, err := check(root)
		if err == nil {
			return value.(block), left, true, nil
		}
		var strange *unknownError
		if !errors.As(err, &strange) {
			return nil, nil, true, err
		}
		if len(left) == maxUnknown { // every one needs another pass
			return nil, nil, true, fail(strange.node, "more than %d unknown entries", maxUnknown)
		}
		place, _ := takeOut(root, strange.node)
		if place == "" { // an empty name
			place = "?"
		}
		name := []rune(strings.Join(strings.Fields(place), " "))
		left = append(left, Unknown{strange.node.Line, string(name[:min(len(name), 80)])})
	}
}

// takeOut removes the name or value gone below node, and gives its place. A list that has nothing left goes as well, so
// that the default holds instead of an empty list.
func takeOut(node, gone *yaml.Node) (place string, found bool) {
	switch node.Kind {
	case yaml.SequenceNode:
		if i := slices.Index(node.Content, gone); i >= 0 {
			node.Content = slices.Delete(slices.Clone(node.Content), i, i+1)
			return ": " + shown(gone), true
		}
		for _, item := range node.Content {
			if place, found := takeOut(item, gone); found {
				return place, true
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			key, value := node.Content[i], node.Content[i+1]
			remove := func() { node.Content = slices.Delete(slices.Clone(node.Content), i, i+2) }
			if key == gone {
				remove()
				return shown(key), true
			}
			if value == gone {
				remove()
				return shown(key) + ": " + shown(value), true
			}
			if inner, found := takeOut(value, gone); found {
				if value.Kind == yaml.SequenceNode && len(value.Content) == 0 {
					remove()
				}
				if inner != "" && !strings.HasPrefix(inner, ":") {
					inner = "." + inner
				}
				return shown(key) + inner, true
			}
		}
	}
	return "", false
}

func shown(node *yaml.Node) string {
	switch node.Kind {
	case yaml.ScalarNode:
		return node.Value
	case yaml.MappingNode:
		names := []string{}
		for i := 0; i < len(node.Content); i += 2 {
			names = append(names, shown(node.Content[i]))
		}
		return "{" + strings.Join(names, ", ") + "}"
	}
	return "?"
}

// compose reads the YAML of the whole text, nil if there is none.
func compose(text string) (*yaml.Node, error) {
	if !utf8.ValidString(text) {
		return nil, errors.New("line 1: the file is not UTF-8")
	}
	if utf8.RuneCountInString(text) > maxFile {
		return nil, errors.New("line 1: the file is too long")
	}
	var document, second yaml.Node
	decoder := yaml.NewDecoder(bytes.NewReader([]byte(text)))
	if err := decoder.Decode(&document); errors.Is(err, io.EOF) {
		return nil, nil
	} else if err != nil {
		return nil, syntax(err)
	}
	if err := decoder.Decode(&second); err == nil {
		return nil, fail(&second, "only one YAML document is possible")
	} else if !errors.Is(err, io.EOF) {
		return nil, syntax(err)
	}
	// An alias would make a short file arbitrarily large, and nothing here needs one.
	if alias := aliasIn(&document); alias != nil {
		return nil, fail(alias, "aliases are not possible")
	}
	return document.Content[0], nil
}

var yamlLine = regexp.MustCompile(`^yaml: (?:line (\d+): )?`)

func syntax(err error) error {
	parts := yamlLine.FindStringSubmatch(err.Error())
	if parts == nil {
		return fmt.Errorf("line 1: %w", err)
	}
	line := parts[1]
	if line == "" {
		line = "1"
	}
	return fmt.Errorf("line %s: %s", line, strings.TrimPrefix(err.Error(), parts[0]))
}

func aliasIn(node *yaml.Node) *yaml.Node {
	if node.Kind == yaml.AliasNode {
		return node
	}
	for _, inner := range node.Content {
		if found := aliasIn(inner); found != nil {
			return found
		}
	}
	return nil
}

func text(node *yaml.Node) (any, error) {
	if node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		return nil, fail(node, "expected a text")
	}
	if strings.TrimSpace(node.Value) == "" || strings.Contains(node.Value, "\n") {
		return nil, fail(node, "expected a text in one line")
	}
	return node.Value, nil
}

func truth(node *yaml.Node) (any, error) {
	if value := strings.ToLower(node.Value); node.Kind == yaml.ScalarNode && node.Tag == "!!bool" && (value == "true" || value == "false") {
		return value == "true", nil
	}
	return nil, fail(node, "expected true or false")
}

var decimal = regexp.MustCompile(`^[0-9]{1,15}$`)

func integer(low, high int) check {
	return func(node *yaml.Node) (any, error) {
		if node.Kind != yaml.ScalarNode || node.Tag != "!!int" {
			return nil, fail(node, "expected a whole number")
		}
		if decimal.MatchString(node.Value) {
			if value, err := strconv.Atoi(node.Value); err == nil && low <= value && value <= high {
				return value, nil
			}
		}
		return nil, fail(node, "expected a whole number from %d to %d", low, high)
	}
}

func dollars(node *yaml.Node) (any, error) {
	if node.Kind == yaml.ScalarNode {
		if amount, err := money.Parse(node.Value); err == nil && amount > 0 {
			return amount, nil
		}
	}
	return nil, fail(node, "expected an amount in dollars above 0")
}

func choice(values ...string) check {
	return func(node *yaml.Node) (any, error) {
		value, err := text(node)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(values, value.(string)) {
			return nil, unknown(node, "unknown value '%s', possible: %s", value, strings.Join(values, ", "))
		}
		return value, nil
	}
}

func matching(fits func(string) bool, wanted string) check {
	return func(node *yaml.Node) (any, error) {
		value, err := text(node)
		if err != nil {
			return nil, err
		}
		if !fits(value.(string)) {
			return nil, fail(node, "expected %s", wanted)
		}
		return value, nil
	}
}

func pattern(expression, wanted string) check {
	return matching(regexp.MustCompile(`^(?:`+expression+`)$`).MatchString, wanted)
}

var (
	accountNumber = regexp.MustCompile(`^[1-9][0-9]{0,11}$`)
	// Also bots such as "renovate[bot]", and names that a company manages, which contain "_".
	login = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,99}(\[bot\])?$`)
	clock = regexp.MustCompile(`^([01]?[0-9]|2[0-3]):([0-5][0-9])$`)
)

// account reads a number or a name. In quotes, it stays a name, also if it only consists of digits.
func account(node *yaml.Node) (any, error) {
	if node.Kind == yaml.ScalarNode {
		if node.Tag == "!!int" && accountNumber.MatchString(node.Value) {
			number, err := strconv.ParseInt(node.Value, 10, 64)
			return Account{Number: number}, err
		}
		if node.Tag == "!!str" && login.MatchString(node.Value) {
			return Account{Name: strings.ToLower(node.Value)}, nil
		}
	}
	return nil, fail(node, "expected the name of a GitHub account or its number. Put a name in quotes if YAML reads it as something else")
}

func clockTime(node *yaml.Node) (any, error) {
	parts := clock.FindStringSubmatch(node.Value)
	if node.Kind != yaml.ScalarNode || parts == nil {
		return nil, fail(node, "expected a time from 00:00 to 23:59, such as 04:00")
	}
	return fmt.Sprintf("%02s:%s", parts[1], parts[2]), nil
}

// list leaves out what it contains already. T is the type of the values.
func list[T comparable](one check, minimum int) check {
	return func(node *yaml.Node) (any, error) {
		if node.Kind != yaml.SequenceNode {
			return nil, fail(node, "expected a list")
		}
		if len(node.Content) < minimum {
			return nil, fail(node, "the list must not be empty")
		}
		found := make([]T, 0, len(node.Content))
		for _, item := range node.Content {
			value, err := one(item)
			if err != nil {
				return nil, err
			}
			found = append(found, value.(T))
		}
		return unique(found), nil
	}
}

// unique leaves out what comes again, in a list of its own.
func unique[T comparable](values []T) []T {
	seen := make(map[T]struct{}, len(values))
	found := make([]T, 0, len(values))
	for _, value := range values {
		if _, again := seen[value]; !again {
			seen[value] = struct{}{}
			found = append(found, value)
		}
	}
	return found
}

func mapping(settings []setting, required ...string) check {
	names := make([]string, len(settings))
	for i, one := range settings {
		names[i] = one.name
	}
	possible := strings.Join(names, ", ")
	return func(node *yaml.Node) (any, error) {
		if node.Kind != yaml.MappingNode {
			return nil, fail(node, "expected settings such as %s", possible)
		}
		found := block{}
		for i := 0; i+1 < len(node.Content); i += 2 {
			key, name := node.Content[i], "?"
			if key.Kind == yaml.ScalarNode {
				name = key.Value
			}
			place := slices.Index(names, name)
			if place < 0 {
				return nil, unknown(key, "unknown setting '%s', possible: %s", name, possible)
			}
			if _, twice := found[name]; twice {
				return nil, fail(key, "'%s' is set twice", name)
			}
			value, err := settings[place].check(node.Content[i+1])
			if err != nil {
				return nil, err
			}
			found[name] = value
		}
		missing := []string{}
		for _, name := range required {
			if _, ok := found[name]; !ok {
				missing = append(missing, name)
			}
		}
		if len(missing) > 0 {
			return nil, fail(node, "missing: %s", strings.Join(missing, ", "))
		}
		return found, nil
	}
}

// in gives a block inside of this one, empty if the file does not have it.
func (b block) in(name string) block {
	inner, _ := b[name].(block)
	return inner
}

// set takes over a value if the file has it.
func set[T any](to *T, from block, name string) {
	if value, ok := from[name].(T); ok {
		*to = value
	}
}

// UnmarshalJSON reads what MarshalJSON has written.
func (u *Unknown) UnmarshalJSON(data []byte) error {
	return json.Unmarshal(data, &[]any{&u.Line, &u.Name})
}

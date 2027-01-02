package review

import (
	"encoding/json"
	"errors"
	"math"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

// tool of the model.
type tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"input_schema"`
	Strict      bool            `json:"strict"`
	call        func(given *arguments) (string, error)
}

// toolsOf is what the model may do: read this one commit, nothing else. Everything comes from the objects of git, so no link
// leads anywhere, and no name leads to a file of the container.
//
// @relation(REV-017, scope=function)
func toolsOf(s *snapshot.Snapshot) []tool {
	return []tool{
		{"list_files", "Lists the files below a directory. An empty string lists all files.",
			json.RawMessage(`{"type":"object","properties":{"directory":{"type":"string"}},"required":["directory"],"additionalProperties":false}`), true,
			func(given *arguments) (string, error) {
				directory := given.text("directory")
				if given.wrong != nil {
					return "", given.wrong
				}
				return s.List(directory)
			}},
		{"read_file", "Reads a file with line numbers, at most 400 lines at once.",
			json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"first_line":{"type":["integer","null"]},` +
				`"last_line":{"type":["integer","null"]}},"required":["path","first_line","last_line"],"additionalProperties":false}`), true,
			func(given *arguments) (string, error) {
				path, first, last := given.text("path"), given.line("first_line", 1), given.line("last_line", math.MaxInt)
				if given.wrong != nil {
					return "", given.wrong
				}
				return s.Read(path, first, last)
			}},
		{"search", "Searches all files, or one file or directory, for an extended regular expression. An empty path means all files.",
			json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string"},"path":{"type":"string"}},` +
				`"required":["pattern","path"],"additionalProperties":false}`), true,
			func(given *arguments) (string, error) {
				pattern, path := given.text("pattern"), given.text("path")
				if given.wrong != nil {
					return "", given.wrong
				}
				if strings.Contains(pattern+path, "\x00") {
					return "", toolError("ValueError: embedded null byte")
				}
				return s.Search(pattern, path)
			}},
	}
}

// toolError is a reason that the model may read.
type toolError string

func (e toolError) Error() string { return string(e) }

// arguments of a call. The API checks them against the schema, but nothing here relies on it.
type arguments struct {
	values map[string]json.RawMessage
	wrong  error // the first one that is missing or has another type
}

func (a *arguments) read(name string, into any) {
	raw, known := a.values[name]
	switch {
	case a.wrong != nil:
	case !known:
		a.wrong = toolError("KeyError: '" + name + "'")
	case json.Unmarshal(raw, into) != nil:
		a.wrong = toolError("TypeError: " + name + " has the wrong type")
	}
}

func (a *arguments) text(name string) string {
	var found *string
	if a.read(name, &found); found == nil {
		if a.wrong == nil {
			a.wrong = toolError("TypeError: " + name + " has the wrong type")
		}
		return ""
	}
	return *found
}

// line is a number that can be null.
func (a *arguments) line(name string, otherwise int) int {
	var found *whole
	if a.read(name, &found); found == nil {
		return otherwise
	}
	return int(*found)
}

// use a tool. The error is for the model, and names nothing of the container.
func use(tools []tool, name string, input json.RawMessage) (string, error) {
	for _, one := range tools {
		if one.Name != name {
			continue
		}
		given := &arguments{}
		if json.Unmarshal(input, &given.values) != nil || given.values == nil {
			return "", toolError("TypeError: the arguments are no object")
		}
		text, err := one.call(given)
		var ours toolError
		var problem *snapshot.Error
		switch {
		case err == nil || errors.As(err, &ours):
			return text, err
		case errors.As(err, &problem):
			return "", toolError("SnapshotError: " + problem.Text)
		}
		return "", toolError("OSError: the tool did not work")
	}
	return "", toolError("KeyError: '" + characters.First(name, 100) + "'")
}

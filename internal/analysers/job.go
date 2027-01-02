package analysers

import (
	"context"
	"encoding/base64"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
)

// A job and its answer on their way between the containers. Names of files that are no text keep their bytes, which
// encoding/json would replace.

const maxReason = 500

// Job for the container of the analysers, as JSON.
func Job(number int, files map[string][]byte) []byte {
	var out strings.Builder
	fmt.Fprintf(&out, `{"number": %d, "files": {`, number)
	for i, name := range slices.Sorted(maps.Keys(files)) {
		if i > 0 {
			out.WriteString(", ")
		}
		out.WriteString(quote(name) + `: "`)
		to := base64.NewEncoder(base64.StdEncoding, &out)
		_, _ = to.Write(files[name]) // a builder takes everything
		_ = to.Close()
		out.WriteByte('"')
	}
	out.WriteString("}}")
	return []byte(out.String())
}

// Answer does a job, and gives the answer as JSON.
func Answer(ctx context.Context, job []byte, lists string) []byte {
	number, files, err := readJob(string(job))
	var found []Row
	if err == nil {
		found, err = CheckHere(ctx, number, files, lists)
	}
	switch {
	case err == ErrNotInstalled: //nolint:errorlint // it is never wrapped
		return []byte(`{"missing": true}`)
	case err != nil:
		return []byte(`{"error": ` + quote(err.Error()) + `}`)
	}
	var out strings.Builder
	out.WriteString(`{"rows": [`)
	for i, row := range found {
		if i > 0 {
			out.WriteString(", ")
		}
		fmt.Fprintf(&out, "[%s, %d, %s, %s]", quote(row.Path), row.Line, quote(row.Rule), quote(row.Text))
	}
	out.WriteString("]}")
	return []byte(out.String())
}

func readJob(text string) (int, map[string][]byte, error) {
	broken := &OutputError{"an unreadable job"}
	value, problem := readJSON(text)
	if problem != nil {
		return 0, nil, broken
	}
	job, _ := value.(map[string]any)
	written, isNumber := job["number"].(number)
	given, isObject := job["files"].(map[string]any)
	place, err := strconv.Atoi(string(written))
	if !isNumber || !isObject || err != nil {
		return 0, nil, broken
	}
	files := map[string][]byte{}
	for name, content := range given {
		coded, ok := content.(string)
		if !ok {
			return 0, nil, broken
		}
		if files[name], err = base64.StdEncoding.DecodeString(coded); err != nil {
			return 0, nil, broken
		}
	}
	return place, files, nil
}

// Through gives a check that somebody else does. exchange brings the job there and the answer back.
func Through(exchange func(ctx context.Context, job []byte) ([]byte, error)) CheckFunc {
	return func(ctx context.Context, number int, files map[string][]byte) ([]Row, error) {
		answer, err := exchange(ctx, Job(number, files))
		if err != nil {
			return nil, err
		}
		return readAnswer(string(answer))
	}
}

func readAnswer(text string) ([]Row, error) {
	value, err := jsonOf(text)
	if err != nil {
		return nil, err
	}
	answer, _ := value.(map[string]any)
	if !empty(answer["missing"]) {
		return nil, ErrNotInstalled
	}
	if reason, failed := answer["error"]; failed {
		said, err := textOf(reason)
		if err != nil {
			return nil, err
		}
		return nil, &OutputError{characters.First(said, maxReason)}
	}
	list, ok := answer["rows"].([]any)
	if !ok {
		return nil, unexpected("no messages")
	}
	found := make([]Row, 0, len(list))
	for _, one := range list {
		row, ok := one.([]any)
		if !ok || len(row) != 4 {
			return nil, unexpected("a message without a place, a rule or a text")
		}
		line, err := lineOf(row[1])
		if err != nil {
			return nil, err
		}
		var texts [3]string
		for i, part := range []any{row[0], row[2], row[3]} {
			if texts[i], err = textOf(part); err != nil {
				return nil, err
			}
		}
		found = append(found, Row{texts[0], line, texts[1], texts[2]})
	}
	return found, nil
}

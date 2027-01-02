package job

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/analysers"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/recipe"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

// canonical JSON, as the cases have it.
func canonical(t *testing.T, raw []byte) string {
	t.Helper()
	reader := json.NewDecoder(bytes.NewReader(raw))
	reader.UseNumber()
	var found any
	if err := reader.Decode(&found); err != nil {
		t.Fatal(err, string(raw[:min(len(raw), 300)]))
	}
	var out strings.Builder
	to := json.NewEncoder(&out)
	to.SetEscapeHTML(false)
	if err := to.Encode(numbers(found)); err != nil {
		t.Fatal(err)
	}
	// encoding/json escapes these two always. A backslash in front of them would be doubled.
	text := strings.TrimSuffix(out.String(), "\n")
	var clean strings.Builder
	for i := 0; i < len(text); i++ {
		if text[i] != '\\' {
			clean.WriteByte(text[i])
			continue
		}
		if rest := text[i:]; strings.HasPrefix(rest, `\u2028`) || strings.HasPrefix(rest, `\u2029`) {
			clean.WriteString(map[byte]string{'8': "\u2028", '9': "\u2029"}[rest[5]])
			i += 5
		} else {
			clean.WriteString(rest[:2])
			i++
		}
	}
	return clean.String()
}

func numbers(value any) any {
	switch found := value.(type) {
	case map[string]any:
		for name, one := range found {
			found[name] = numbers(one)
		}
	case []any:
		for i, one := range found {
			found[i] = numbers(one)
		}
	case json.Number:
		if strings.ContainsAny(string(found), ".eE") {
			value, _ := found.Float64()
			return json.Number(strconv.FormatFloat(value, 'g', -1, 64))
		}
	}
	return value
}

// same compares with what was kept, which is a hash of a long text.
func same(text, want string) bool {
	if size, hash, short := strings.Cut(want, " "); short && len(hash) == 64 && size == strconv.Itoa(utf8.RuneCountInString(text)) {
		sum := sha256.Sum256([]byte(text))
		return hex.EncodeToString(sum[:]) == hash
	}
	return text == want
}

// coordinator gives the recorded answers and compares what it is asked.
type coordinator struct {
	*testing.T
	name    string
	answers []json.RawMessage
	said    [][]any
	to      bytes.Buffer
}

func (c *coordinator) heard(what []any) {
	c.Helper()
	if len(c.said) == 0 {
		c.Fatalf("%s: more than was recorded: %.300v", c.name, what)
	}
	want := c.said[0]
	c.said = c.said[1:]
	got, expected := what[len(what)-1].(string), want[len(want)-1].(string)
	if !slices.Equal(what[:len(what)-1], want[:len(want)-1]) || !same(got, expected) {
		at := 0
		for at < min(len(got), len(expected)) && got[at] == expected[at] {
			at++
		}
		from := max(0, at-200)
		c.Fatalf("%s: %v\n%.700s\ninstead of %v\n%.700s", c.name, what[:len(what)-1], got[from:], want[:len(want)-1], expected[min(from, len(expected)):])
	}
}

func (c *coordinator) next() json.RawMessage {
	answer := c.answers[0]
	c.answers = c.answers[1:]
	return answer
}

func (c *coordinator) Read(into []byte) (int, error) { return c.to.Read(into) }

func (c *coordinator) Write(line []byte) (int, error) {
	var told struct {
		Ask, Tell         string
		Guide             bool
		Request, Progress json.RawMessage
	}
	if err := json.Unmarshal(line, &told); err != nil {
		c.Fatal(err)
	}
	switch {
	case told.Tell != "":
		c.heard([]any{told.Tell, canonical(c.T, told.Progress)})
		return len(line), nil
	case told.Ask == "message" && told.Guide:
		c.heard([]any{"guide", canonical(c.T, told.Request)})
	case told.Ask == "message":
		c.heard([]any{"message", canonical(c.T, told.Request)})
	default:
		var about map[string]any
		_ = json.Unmarshal(line, &about)
		delete(about, "ask")
		raw, _ := json.Marshal(about)
		c.heard([]any{told.Ask, canonical(c.T, raw)})
	}
	c.to.Write(append(c.next(), '\n'))
	return len(line), nil
}

func (c *coordinator) check(_ context.Context, number int, files map[string][]byte) ([]analysers.Row, error) {
	given := [][2]string{}
	for name, data := range files {
		raw, _ := json.Marshal(data) // in Base64
		given = append(given, [2]string{snapshot.Shown(name), string(raw[1 : len(raw)-1])})
	}
	slices.SortFunc(given, func(a, b [2]string) int { return cmp.Compare(a[0], b[0]) })
	raw, _ := json.Marshal(given)
	c.heard([]any{"check", float64(number), canonical(c.T, raw)})
	var answer struct {
		Rows    [][4]any
		Missing bool
		Error   string
	}
	if err := json.Unmarshal(c.next(), &answer); err != nil {
		c.Fatal(err)
	}
	if answer.Missing {
		return nil, analysers.ErrNotInstalled
	}
	if answer.Error != "" {
		return nil, &analysers.OutputError{Text: answer.Error}
	}
	rows := make([]analysers.Row, len(answer.Rows))
	for i, one := range answer.Rows {
		rows[i] = analysers.Row{Path: recipe.Path(one[0].(string)), Line: int(one[1].(float64)), Rule: one[2].(string), Text: one[3].(string)}
	}
	return rows, nil
}

// begin with an order in which a number stands for the settings.
func (j *job) begin(raw json.RawMessage, all []config.Review) error {
	var found map[string]json.RawMessage
	if err := json.Unmarshal(raw, &found); err != nil {
		return err
	}
	which, err := strconv.Atoi(string(found["settings"]))
	if err != nil {
		return err
	}
	delete(found, "settings")
	if raw, err = json.Marshal(found); err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &j.order); err != nil {
		return err
	}
	j.Settings = all[which]
	return nil
}

// The last version in Python wrote down the cases in testdata. They are fixed examples now and must not change. With CLAWDIGGER_REVIEWS,
// they are from another file.
//
// @relation(REV-004, REV-078, scope=function)
func TestReviewsAsRecorded(t *testing.T) {
	t.Parallel()
	for _, one := range recipe.Cases[[]struct {
		Seed     int
		Recipe   []recipe.Commit
		Names    []string
		Settings []config.Review
		Played   []struct {
			Job     json.RawMessage
			Answers []json.RawMessage
			Said    [][]any
			Last    string
		}
	}](t, cmp.Or(os.Getenv("CLAWDIGGER_REVIEWS"), "testdata/reviews.json")) {
		t.Run(strconv.Itoa(one.Seed), func(t *testing.T) {
			t.Parallel()
			folder, names := recipe.Build(t, one.Recipe)
			if !slices.Equal(names, one.Names) {
				t.Fatal("other commits than were recorded")
			}
			for number, played := range one.Played {
				c := &coordinator{T: t, name: fmt.Sprint("job ", number), answers: played.Answers, said: played.Said}
				j := &job{channel: &channel{bufio.NewReader(c), c}, repository: folder, check: c.check}
				last, err := j.last(t.Context(), func() error { return j.begin(played.Job, one.Settings) })
				if err != nil {
					t.Fatal(c.name, err)
				}
				if len(c.said) > 0 {
					t.Errorf("%s: less than was recorded: %.300v", c.name, c.said[0])
				}
				raw, err := json.Marshal(last)
				if err != nil {
					t.Fatal(err)
				}
				text := canonical(t, raw)
				if before, _, broken := strings.Cut(text, "ProviderError: no readable answer:"); broken { // the last version in Python had other words for a broken answer
					text = before + `ProviderError: no readable answer:"}`
				}
				c.said = [][]any{{"last", played.Last}}
				c.heard([]any{"last", text})
			}
		})
	}
}

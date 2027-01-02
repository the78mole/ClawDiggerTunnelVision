package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/model"
)

const (
	maxTurns  = 40
	maxTokens = 32_000
	// The coordinator takes no longer message. No model reads as much, by far.
	maxRequest = 60 << 20
	// Characters of the answer of one tool. A single line of a file can be as long as the file.
	maxToolText = 1_000_000
)

// Usage of the model for one or more requests, in tokens.
type Usage struct {
	Input          int64   `json:"input"`
	Output         int64   `json:"output"`
	CacheWrite     int64   `json:"cache_write"`
	CacheRead      int64   `json:"cache_read"`
	Calls          int64   `json:"calls"`
	CacheWriteHour int64   `json:"cache_write_hour"` // part of CacheWrite that is kept for an hour
	Saved          float64 `json:"saved"`            // dollars that batches saved
}

func (u *Usage) add(other Usage) {
	u.Input += other.Input
	u.Output += other.Output
	u.CacheWrite += other.CacheWrite
	u.CacheRead += other.CacheRead
	u.Calls += other.Calls
	u.CacheWriteHour += other.CacheWriteHour
	u.Saved += other.Saved
}

// Cost in dollars. The coordinator does not trust it, and counts for itself what it has paid.
func (u *Usage) Cost(name string) float64 {
	return model.Dollars(name, model.Usage{Input: u.Input, Output: u.Output, Write: u.CacheWrite, WriteHour: u.CacheWriteHour, Read: u.CacheRead},
		u.Calls) - u.Saved
}

// ModelError means that the model gave no usable answer.
type ModelError struct{ Text string }

func (e *ModelError) Error() string { return e.Text }

var errTooLarge = &ModelError{"the change is too large for a model"}

// Answer of the model to one request, as the API gives it.
type Answer struct {
	Message json.RawMessage `json:"message"`
	Batched bool            `json:"batched"`
}

// Model is a language model that somebody else reaches.
type Model struct {
	Name    string
	Effort  string
	Hour    bool     // the cache lasts an hour instead of 5 minutes, because most batches need longer
	MaxCost *float64 // in dollars, nil: no limit. No request starts after that, and the last one may exceed it
	// Send a request. A ModelError is the reason why there is no answer, every other error ends the review.
	Send  func(ctx context.Context, request json.RawMessage) (*Answer, error)
	spent float64
}

type object = map[string]any

func (m *Model) cache() any {
	if m.Hour {
		return struct {
			Type string `json:"type"`
			TTL  string `json:"ttl"`
		}{"ephemeral", "1h"}
	}
	return object{"type": "ephemeral"}
}

// textBlock of a request.
type textBlock struct {
	Type  string `json:"type"`
	Text  string `json:"text"`
	Cache any    `json:"cache_control,omitempty"`
}

type toolResult struct {
	Type    string `json:"type"`
	ID      string `json:"tool_use_id"`
	Content string `json:"content"`
	Failed  bool   `json:"is_error"`
}

type message struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type request struct {
	Model     string      `json:"model"`
	MaxTokens int         `json:"max_tokens"`
	System    []textBlock `json:"system"`
	Messages  []message   `json:"messages"`
	Tools     []tool      `json:"tools"`
	Cache     any         `json:"cache_control"`
	Output    any         `json:"output_config"`
	Choice    any         `json:"tool_choice,omitempty"`
}

// said is what the engine reads in an answer. The blocks go back as they came, because the API refuses changed ones.
type said struct {
	Stop    string            `json:"stop_reason"`
	Content []json.RawMessage `json:"content"`
	Usage   struct {
		Input  int64 `json:"input_tokens"`
		Output int64 `json:"output_tokens"`
		Write  int64 `json:"cache_creation_input_tokens"`
		Read   int64 `json:"cache_read_input_tokens"`
		Kinds  struct {
			Hour int64 `json:"ephemeral_1h_input_tokens"`
		} `json:"cache_creation"`
	} `json:"usage"`
}

type block struct {
	Type  string          `json:"type"`
	Text  string          `json:"text"`
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// ask lets the model work with the tools until it answers by the schema, and reads the answer with "read". Calls with the same
// system, material, tools and schema can share a cache. What it has used comes back also with an error.
func (m *Model) ask(ctx context.Context, system, material, task string, tools []tool, schema json.RawMessage, read func(answer []byte) error) (Usage, error) {
	var used Usage
	cache := m.cache()
	asked := request{Model: m.Name, MaxTokens: maxTokens, System: []textBlock{{"text", system, cache}},
		Messages: []message{{"user", []textBlock{{"text", material, cache}, {"text", task, nil}}}}, Tools: tools, Cache: cache,
		Output: object{"effort": m.Effort, "format": object{"type": "json_schema", "schema": schema}}}
	refused := false // whether an answer was against the schema once
	for turn := range maxTurns + 1 {
		if m.MaxCost != nil && m.spent >= *m.MaxCost {
			return used, &ModelError{fmt.Sprintf("cost limit of %.2f $ reached", *m.MaxCost)}
		}
		if len(tools) > 0 { // without tools, the API refuses a choice
			asked.Choice = object{"type": map[bool]string{true: "none", false: "auto"}[turn == maxTurns]}
		}
		found, err := m.once(ctx, &asked, &used)
		if err != nil {
			return used, err
		}
		blocks := make([]block, len(found.Content))
		for i, raw := range found.Content {
			if err := json.Unmarshal(raw, &blocks[i]); err != nil {
				return used, &ModelError{"no readable answer: an unknown block"}
			}
		}
		switch {
		case found.Stop == "tool_use":
			results, err := call(ctx, tools, blocks)
			if err != nil {
				return used, err
			}
			asked.Messages = append(asked.Messages, message{"assistant", found.Content}, message{"user", results})
		case found.Stop == "schema_enforcement_failed" && !refused:
			refused = true
		case found.Stop != "end_turn":
			return used, &ModelError{"stopped with " + characters.First(found.Stop, 100)}
		default:
			return used, readLast(blocks, read)
		}
	}
	return used, &ModelError{"no answer after the last turn"}
}

// once sends the request and counts what the answer has cost.
func (m *Model) once(ctx context.Context, asked *request, used *Usage) (*said, error) {
	var body strings.Builder
	to := json.NewEncoder(&body)
	to.SetEscapeHTML(false)
	if err := to.Encode(asked); err != nil {
		return nil, err
	}
	if body.Len() > maxRequest {
		return nil, errTooLarge
	}
	answer, err := m.Send(ctx, json.RawMessage(strings.TrimSuffix(body.String(), "\n")))
	if err != nil {
		return nil, err
	}
	found := &said{}
	if err := json.Unmarshal(answer.Message, found); err != nil {
		return nil, &ModelError{"no readable answer: no message"}
	}
	one := Usage{Input: found.Usage.Input, Output: found.Usage.Output, CacheWrite: found.Usage.Write, CacheRead: found.Usage.Read, Calls: 1,
		CacheWriteHour: found.Usage.Kinds.Hour}
	if answer.Batched {
		one.Saved = one.Cost(m.Name) / 2
	}
	used.add(one)
	m.spent += one.Cost(m.Name)
	return found, nil
}

// call every tool that the model wants.
func call(ctx context.Context, tools []tool, blocks []block) ([]toolResult, error) {
	results := []toolResult{}
	for _, one := range blocks {
		if one.Type != "tool_use" {
			continue
		}
		text, err := use(tools, one.Name, one.Input)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			text = err.Error()
		}
		if size := utf8.RuneCountInString(text); size > maxToolText {
			text = characters.First(text, maxToolText) + fmt.Sprintf("\n[%d more characters are left out]", size-maxToolText)
		}
		results = append(results, toolResult{"tool_result", one.ID, text, err != nil})
	}
	if len(results) == 0 {
		return nil, &ModelError{"no readable answer: it names no tool"}
	}
	return results, nil
}

// readLast reads the last text of an answer, which has to be JSON.
func readLast(blocks []block, read func([]byte) error) error {
	for i := len(blocks) - 1; i >= 0; i-- {
		if blocks[i].Type != "text" {
			continue
		}
		if err := read([]byte(blocks[i].Text)); err != nil {
			return &ModelError{"no readable answer: " + reason(err)}
		}
		return nil
	}
	return &ModelError{"no readable answer: there is no text"}
}

// reason is an error of encoding/json without the names of types in this program.
func reason(err error) string {
	var syntax *json.SyntaxError
	var kind *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syntax):
		return fmt.Sprintf("%s (byte %d)", syntax.Error(), syntax.Offset)
	case errors.As(err, &kind):
		return fmt.Sprintf("%s in %q", kind.Value, kind.Field)
	}
	return err.Error()
}

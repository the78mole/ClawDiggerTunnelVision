package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/model"
)

type object = map[string]json.RawMessage

type event struct {
	Type    string          `json:"type"`
	Index   int             `json:"index"`
	Message object          `json:"message"`
	Block   object          `json:"content_block"`
	Delta   json.RawMessage `json:"delta"`
	Usage   object          `json:"usage"`
	Error   struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

// block while it grows. Of every block, only the text that the events name is put together.
type block struct {
	fields    object
	text      map[string]*strings.Builder
	citations []json.RawMessage
	done      bool
}

// answer while it comes.
type answer struct {
	message  object
	usage    object
	blocks   []*block
	received int64 // characters of the model
}

// readStream puts the answer together from server-sent events. Unknown events are left out, as the API asks for.
func readStream(source io.Reader) (*Message, error) {
	lines, found := bufio.NewReader(source), &answer{}
	for {
		line, err := lines.ReadBytes('\n')
		if data, ok := bytes.CutPrefix(line, []byte("data:")); ok && err == nil {
			var next event
			if json.Unmarshal(data, &next) != nil {
				return found.soFar(), &Error{Text: "an unreadable event"}
			}
			done, failed := found.add(next)
			if failed != nil {
				return found.soFar(), failed
			}
			if done {
				break
			}
		}
		if errors.Is(err, io.EOF) {
			return found.soFar(), &Error{Text: "the answer broke off"}
		} else if err != nil {
			return found.soFar(), &Error{Text: "the answer broke off: " + short(err.Error())}
		}
	}
	data, err := found.data()
	if err != nil {
		return found.soFar(), err
	}
	message, err := readMessage(data)
	if err != nil {
		return found.soFar(), err
	}
	return message, nil
}

func (a *answer) add(next event) (done bool, err error) {
	if next.Type == "error" {
		// The status was sent before. An overloaded API can answer later.
		return false, &Error{Type: short(next.Error.Type), Text: short(next.Error.Type + ": " + next.Error.Message)}
	}
	if a.message == nil {
		if next.Type != "message_start" {
			return false, nil
		}
		a.message = next.Message
		if a.message == nil || json.Unmarshal(a.message["usage"], &a.usage) != nil {
			return false, &Error{Text: "a message without its usage"}
		}
		return false, nil
	}
	switch next.Type {
	case "content_block_start":
		if next.Index != len(a.blocks) || next.Block == nil {
			return false, &Error{Text: "blocks in the wrong order"}
		}
		a.blocks = append(a.blocks, &block{fields: next.Block, text: map[string]*strings.Builder{}})
	case "content_block_delta":
		if next.Index < 0 || next.Index >= len(a.blocks) || a.blocks[next.Index].done {
			return false, &Error{Text: "a part of an unknown block"}
		}
		return false, a.grow(a.blocks[next.Index], next.Delta)
	case "content_block_stop":
		if next.Index >= 0 && next.Index < len(a.blocks) {
			a.blocks[next.Index].done = true
		}
	case "message_delta":
		var last object
		if json.Unmarshal(next.Delta, &last) != nil {
			return false, &Error{Text: "an unreadable end"}
		}
		maps.Copy(a.message, last)
		for name, value := range next.Usage { // the whole sum, not what has been added
			if string(value) != "null" {
				a.usage[name] = value
			}
		}
	case "message_stop":
		return true, nil
	}
	return false, nil
}

func (a *answer) grow(into *block, raw json.RawMessage) error {
	var delta struct {
		Type      string          `json:"type"`
		Text      string          `json:"text"`
		JSON      string          `json:"partial_json"`
		Thinking  string          `json:"thinking"`
		Signature string          `json:"signature"`
		Citation  json.RawMessage `json:"citation"`
	}
	if json.Unmarshal(raw, &delta) != nil {
		return &Error{Text: "an unreadable part of a block"}
	}
	add := func(field, text string) {
		if into.text[field] == nil {
			into.text[field] = &strings.Builder{}
		}
		into.text[field].WriteString(text)
		a.received += int64(len(text))
	}
	switch delta.Type {
	case "text_delta":
		add("text", delta.Text)
	case "input_json_delta":
		add("input", delta.JSON)
	case "thinking_delta":
		add("thinking", delta.Thinking)
	case "signature_delta":
		into.text["signature"] = nil // it always comes whole
		add("signature", delta.Signature)
	case "citations_delta":
		into.citations = append(into.citations, delta.Citation)
	}
	return nil
}

func (a *answer) data() (json.RawMessage, error) {
	content := make([]object, 0, len(a.blocks))
	for _, one := range a.blocks {
		for field, text := range one.text {
			grown := text.String()
			if field == "input" {
				if grown == "" {
					continue
				}
				if !json.Valid([]byte(grown)) {
					if string(a.message["stop_reason"]) == `"tool_use"` {
						return nil, &Error{Text: "the model called a tool with unreadable values"}
					}
					continue // cut off, and nobody will call the tool
				}
				one.fields[field] = json.RawMessage(grown)
				continue
			}
			var before string
			if field != "signature" && one.fields[field] != nil && json.Unmarshal(one.fields[field], &before) != nil {
				return nil, &Error{Text: "a block without text"}
			}
			whole, err := json.Marshal(before + grown)
			if err != nil {
				return nil, err
			}
			one.fields[field] = whole
		}
		if one.citations != nil {
			all, err := json.Marshal(one.citations)
			if err != nil {
				return nil, err
			}
			one.fields["citations"] = all
		}
		content = append(content, one.fields)
	}
	for name, value := range map[string]any{"content": content, "usage": a.usage} {
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		a.message[name] = raw
	}
	return json.Marshal(a.message)
}

// soFar has only the usage of an answer that broke off. The API tells the output at the end, so what has come counts.
func (a *answer) soFar() *Message {
	if a.usage == nil {
		return &Message{}
	}
	raw, err := json.Marshal(a.usage)
	if err != nil {
		return &Message{}
	}
	used, err := readUsage(raw)
	if err != nil {
		return &Message{}
	}
	used.Output = max(used.Output, a.received/3)
	return &Message{Usage: used}
}

func readMessage(data json.RawMessage) (*Message, error) {
	var found struct {
		Type    string            `json:"type"`
		Role    string            `json:"role"`
		Content []json.RawMessage `json:"content"`
		Stop    string            `json:"stop_reason"`
		Usage   json.RawMessage   `json:"usage"`
	}
	if json.Unmarshal(data, &found) != nil || found.Type != "message" || found.Role != "assistant" || found.Stop == "" {
		return nil, &Error{Text: "an unreadable message"}
	}
	used, err := readUsage(found.Usage)
	return &Message{Data: data, Stop: found.Stop, Usage: used}, err
}

func readUsage(raw json.RawMessage) (model.Usage, error) {
	var found struct {
		Input   *int64 `json:"input_tokens"`
		Output  *int64 `json:"output_tokens"`
		Write   int64  `json:"cache_creation_input_tokens"`
		Read    int64  `json:"cache_read_input_tokens"`
		Written struct {
			Hour int64 `json:"ephemeral_1h_input_tokens"`
		} `json:"cache_creation"`
	}
	if json.Unmarshal(raw, &found) != nil || found.Input == nil || found.Output == nil {
		return model.Usage{}, &Error{Text: "a message without its usage"}
	}
	return model.Usage{Input: *found.Input, Output: *found.Output, Write: found.Write, WriteHour: found.Written.Hour, Read: found.Read}, nil
}

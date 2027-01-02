// Package engine leads a review that runs in a container without network, keys and database. The program there is
// clawdigger-engine. It reads files of strangers, so one of them could take it over. Here every wish of it is checked.
//
// @relation(REV-903, scope=file)
package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/model"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/money"
)

const (
	maxTokens = 32_000 // of an answer
	// At least so many bytes of a request are a token, on average.
	bytesPerToken = 3
)

// Policy is what the coordinator has decided about the requests of a review.
type Policy struct {
	Model  string
	Effort string
	Hour   bool // the cache lasts an hour instead of 5 minutes
	Small  bool // a small model for the guide, which gets no tools
}

// Request to the model that is harmless: it reaches nothing but the model. Tools of the API, such as one that fetches web
// pages, other servers and addresses of files are not possible, because nothing here knows them.
type Request struct {
	Body []byte
	// What it costs at most, if nothing of it is in the cache and the answer is as long as possible. In a batch less.
	Most, MostInBatch money.Money
}

type cache struct {
	Type string `json:"type"`
	TTL  string `json:"ttl,omitempty"`
}

type text struct {
	Type  string `json:"type"`
	Text  string `json:"text"`
	Cache *cache `json:"cache_control,omitempty"`
}

type toolResult struct {
	Type    string `json:"type"`
	ID      string `json:"tool_use_id"`
	Content string `json:"content"`
	Failed  bool   `json:"is_error"`
}

type message struct {
	Role    string            `json:"role"`
	Content []json.RawMessage `json:"content"`
}

type tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"input_schema"`
	Strict      bool            `json:"strict"`
}

type choice struct {
	Type string `json:"type"`
}

type body struct {
	Model     string    `json:"model"`
	MaxTokens int       `json:"max_tokens"`
	System    []text    `json:"system"`
	Messages  []message `json:"messages"`
	Tools     []tool    `json:"tools,omitempty"`
	Choice    *choice   `json:"tool_choice,omitempty"`
	Cache     *cache    `json:"cache_control,omitempty"`
	Output    struct {
		Effort string `json:"effort"`
		Format struct {
			Type   string          `json:"type"`
			Schema json.RawMessage `json:"schema"`
		} `json:"format"`
	} `json:"output_config"`
}

// Read checks a request of the engine and writes it anew. So nothing goes on that was not understood here, such as a name
// that is there twice.
func (p Policy) Read(raw json.RawMessage) (*Request, error) {
	var found body
	if err := strict(raw, &found); err != nil {
		return nil, fmt.Errorf("the request: %w", err)
	}
	if found.Model != p.Model || found.Output.Effort != p.Effort || found.MaxTokens != maxTokens {
		return nil, errors.New("another model, effort or length than agreed")
	}
	if found.Output.Format.Type != "json_schema" || !isObject(found.Output.Format.Schema) {
		return nil, errors.New("no schema for the answer")
	}
	if found.Choice != nil && found.Choice.Type != "auto" && found.Choice.Type != "none" {
		return nil, errors.New("unknown choice of tools")
	}
	if p.Small && len(found.Tools) > 0 {
		return nil, errors.New("tools for the guide")
	}
	if err := p.cache(found.Cache); err != nil {
		return nil, err
	}
	for _, one := range found.System {
		if err := p.text(one); err != nil {
			return nil, err
		}
	}
	for _, one := range found.Tools {
		if one.Name == "" || !isObject(one.Schema) {
			return nil, errors.New("a tool without name or schema")
		}
	}
	if len(found.Messages) == 0 {
		return nil, errors.New("no message")
	}
	for i, one := range found.Messages {
		read := p.given
		if i%2 == 1 {
			read = said
		}
		if one.Role != [2]string{"user", "assistant"}[i%2] || len(one.Content) == 0 {
			return nil, errors.New("messages in the wrong order")
		}
		for j, block := range one.Content {
			clean, err := read(block)
			if err != nil {
				return nil, err
			}
			one.Content[j] = clean
		}
	}
	return p.priced(found)
}

func (p Policy) priced(found body) (*Request, error) {
	clean, err := json.Marshal(found)
	if err != nil {
		return nil, err
	}
	size := int64(len(clean) / bytesPerToken)
	worst := model.Usage{Write: size, Output: maxTokens}
	if p.Hour {
		worst.WriteHour = size
	}
	most, err := model.Cost(p.Model, worst, false)
	return &Request{clean, most, model.InBatch(most)}, err
}

// Question without tools, for which the coordinator has written everything itself.
func (p Policy) Question(system, material, task string, schema json.RawMessage) (*Request, error) {
	cached := &cache{Type: "ephemeral"}
	content := make([]json.RawMessage, 0, 2)
	for _, one := range []text{{Type: "text", Text: material, Cache: cached}, {Type: "text", Text: task}} {
		raw, err := json.Marshal(one)
		if err != nil {
			return nil, err
		}
		content = append(content, raw)
	}
	asked := body{Model: p.Model, MaxTokens: maxTokens, System: []text{{Type: "text", Text: system, Cache: cached}},
		Messages: []message{{Role: "user", Content: content}}, Cache: cached}
	asked.Output.Effort, asked.Output.Format.Type, asked.Output.Format.Schema = p.Effort, "json_schema", schema
	return p.priced(asked)
}

// JSON that an answer has by its schema. Without a complete one, it is an error.
func (a *Answer) JSON(into any) error {
	var found struct {
		Stop    string `json:"stop_reason"`
		Content []struct{ Type, Text string }
	}
	if err := json.Unmarshal(a.Message, &found); err != nil {
		return err
	}
	if found.Stop != "end_turn" {
		return fmt.Errorf("the model stopped with %s", found.Stop)
	}
	for _, one := range slices.Backward(found.Content) {
		if one.Type == "text" {
			return json.Unmarshal([]byte(one.Text), into)
		}
	}
	return errors.New("the model gave no answer")
}

func (p Policy) cache(found *cache) error {
	want := cache{Type: "ephemeral"}
	if p.Hour {
		want.TTL = "1h"
	}
	if found != nil && *found != want {
		return errors.New("another cache than agreed")
	}
	return nil
}

func (p Policy) text(found text) error {
	if found.Type != "text" {
		return errors.New("a part that is no text")
	}
	return p.cache(found.Cache)
}

// given is a block that the engine has written: a text, or what a tool has found.
func (p Policy) given(raw json.RawMessage) (json.RawMessage, error) {
	var kind struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &kind); err != nil {
		return nil, err
	}
	if kind.Type == "tool_result" {
		var found toolResult
		if err := strict(raw, &found); err != nil || found.Type != kind.Type || found.ID == "" {
			return nil, errors.New("an unreadable result of a tool")
		}
		return json.Marshal(found)
	}
	var found text
	if err := strict(raw, &found); err != nil {
		return nil, fmt.Errorf("a block: %w", err)
	}
	if err := p.text(found); err != nil {
		return nil, err
	}
	return json.Marshal(found)
}

// said is a block of the model. The API refuses changed ones, so fields that are new here stay.
func said(raw json.RawMessage) (json.RawMessage, error) {
	var found map[string]json.RawMessage
	var kind string
	if json.Unmarshal(raw, &found) != nil || json.Unmarshal(found["type"], &kind) != nil {
		return nil, errors.New("an unreadable block of the model")
	}
	switch kind {
	case "text", "thinking", "redacted_thinking", "tool_use":
		if _, ok := found["cache_control"]; ok { // the model writes none, and it would change the price
			return nil, errors.New("another cache than agreed")
		}
		return json.Marshal(found) // every name once
	}
	return nil, errors.New("the model does not say that here")
}

// strict reads exactly one value without unknown fields.
func strict(raw []byte, into any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("more than one value")
	}
	return nil
}

func isObject(raw json.RawMessage) bool {
	var found map[string]json.RawMessage
	return json.Unmarshal(raw, &found) == nil && found != nil
}

// Package claude asks the Claude API. The broker stands between them and adds the key.
//
// Blocks of an answer go on as they came, because the API refuses changed ones later in the same conversation.
// https://platform.claude.com/docs/en/build-with-claude/streaming
package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/broker"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/model"
)

const (
	version   = "2026-10-21" // https://platform.claude.com/docs/en/api/versioning
	maxAnswer = 64 << 20
	attempts  = 6
	longest   = time.Minute // to wait between two attempts
)

// Client for the API.
type Client struct {
	HTTP *http.Client
	URL  string // what stands before /v1
	wait func(context.Context, time.Duration) error
}

// Message is an answer of the model.
type Message struct {
	Data  json.RawMessage
	Stop  string // stop_reason
	Usage model.Usage
}

// Error is an answer of the API that is no message.
type Error struct {
	Status int // 0: the API was not reached, or the answer broke off
	Type   string
	Text   string
	// NotSent means that the request has not left this computer, so it cannot have cost anything.
	NotSent bool
}

func (e *Error) Error() string {
	if e.Status == 0 {
		return "the Claude API: " + e.Text
	}
	return fmt.Sprintf("the Claude API answers %d %s: %s", e.Status, e.Type, e.Text)
}

// Temporary errors can be gone later, without a change of the request.
func (e *Error) Temporary() bool {
	return e.Status == 0 || e.Status == http.StatusRequestTimeout || e.Status == http.StatusConflict ||
		e.Status == http.StatusTooManyRequests || e.Status >= http.StatusInternalServerError
}

// Send gives the answer to a request, which is a JSON object without "stream". If the answer breaks off, the message only
// has its usage so far, because that is paid, and there is an error too.
func (c *Client) Send(ctx context.Context, request []byte) (*Message, error) {
	if !bytes.HasPrefix(request, []byte(`{"`)) {
		return nil, errors.New("the request is no JSON object")
	}
	answer, err := c.ask(ctx, http.MethodPost, "/v1/messages", append([]byte(`{"stream":true,`), request[1:]...), (*Error).Temporary)
	if err != nil {
		return nil, err
	}
	defer answer.Body.Close()
	return readStream(io.LimitReader(answer.Body, maxAnswer))
}

// customID of the only request in a batch.
const customID = "review"

var batchID = regexp.MustCompile(`^[A-Za-z0-9_]{1,100}$`)

var errNoBatch = errors.New("this is no ID of a batch")

// CreateBatch orders an answer that comes within 24 hours and costs half. Gives the ID of the batch.
func (c *Client) CreateBatch(ctx context.Context, request []byte) (string, error) {
	type one struct {
		ID     string          `json:"custom_id"`
		Params json.RawMessage `json:"params"`
	}
	body, err := json.Marshal(map[string][]one{"requests": {{customID, request}}})
	if err != nil {
		return "", err
	}
	// After other errors, the batch could exist already, and would be paid twice.
	refused := func(e *Error) bool { return e.NotSent || e.Status == http.StatusTooManyRequests || e.Status == 529 }
	id, _, err := c.batch(ctx, http.MethodPost, "", body, refused)
	return id, err
}

// Ended says whether the answer of a batch is there.
func (c *Client) Ended(ctx context.Context, batch string) (bool, error) {
	_, ended, err := c.about(ctx, http.MethodGet, batch, "")
	return ended, err
}

// Cancel takes a batch back. Its answer can come, and cost, all the same. Gives whether that is decided already.
func (c *Client) Cancel(ctx context.Context, batch string) (bool, error) {
	_, ended, err := c.about(ctx, http.MethodPost, batch, "/cancel")
	return ended, err
}

// about asks for one batch, or for an action with it.
func (c *Client) about(ctx context.Context, method, id, action string) (string, bool, error) {
	if !batchID.MatchString(id) {
		return "", false, errNoBatch
	}
	return c.batch(ctx, method, "/"+id+action, nil, (*Error).Temporary)
}

func (c *Client) batch(ctx context.Context, method, path string, body []byte, again func(*Error) bool) (string, bool, error) {
	answer, err := c.ask(ctx, method, "/v1/messages/batches"+path, body, again)
	if err != nil {
		return "", false, err
	}
	defer answer.Body.Close()
	var found struct {
		ID    string `json:"id"`
		State string `json:"processing_status"`
	}
	if err := json.NewDecoder(io.LimitReader(answer.Body, 1<<20)).Decode(&found); err != nil || !batchID.MatchString(found.ID) {
		return "", false, &Error{Text: "unreadable answer about a batch"}
	}
	return found.ID, found.State == "ended", nil
}

// Result of a batch that has ended. Without a message and a reason, the model has not begun with it.
type Result struct {
	Message *Message
	Failed  string
}

// Result gives the answer of a batch that has ended.
func (c *Client) Result(ctx context.Context, batch string) (Result, error) {
	if !batchID.MatchString(batch) {
		return Result{}, errNoBatch
	}
	answer, err := c.ask(ctx, http.MethodGet, "/v1/messages/batches/"+batch+"/results", nil, (*Error).Temporary)
	if err != nil {
		return Result{}, err
	}
	defer answer.Body.Close()
	var line struct {
		ID     string `json:"custom_id"`
		Result struct {
			Type    string          `json:"type"`
			Message json.RawMessage `json:"message"`
			Error   struct {
				Error struct {
					Type    string `json:"type"`
					Message string `json:"message"`
				} `json:"error"`
			} `json:"error"`
		} `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(answer.Body, maxAnswer)).Decode(&line); err != nil || line.ID != customID {
		return Result{}, &Error{Text: "unreadable result of a batch"}
	}
	switch line.Result.Type {
	case "succeeded":
		message, err := readMessage(line.Result.Message)
		return Result{Message: message}, err
	case "errored":
		return Result{Failed: short(line.Result.Error.Error.Type + ": " + line.Result.Error.Error.Message)}, nil
	case "canceled", "expired":
		return Result{}, nil
	}
	return Result{}, &Error{Text: "unknown result of a batch"}
}

// ask tries several times while "again" allows it. The caller closes the body.
func (c *Client) ask(ctx context.Context, method, path string, body []byte, again func(*Error) bool) (*http.Response, error) {
	for attempt := 1; ; attempt++ {
		answer, failed, after := c.once(ctx, method, path, body)
		if failed == nil {
			return answer, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		pause := min(500*time.Millisecond<<(attempt-1), 8*time.Second)
		pause -= time.Duration(rand.Int64N(int64(pause) / 4)) //nolint:gosec // only spreads the attempts
		if after > 0 {
			pause = after
		}
		if attempt == attempts || pause > longest || !again(failed) {
			return nil, failed
		}
		wait := c.wait
		if wait == nil {
			wait = sleep
		}
		if err := wait(ctx, pause); err != nil {
			return nil, err
		}
	}
}

func sleep(ctx context.Context, pause time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(pause):
		return nil
	}
}

func (c *Client) once(ctx context.Context, method, path string, body []byte) (*http.Response, *Error, time.Duration) {
	request, err := http.NewRequestWithContext(ctx, method, c.URL+path, bytes.NewReader(body))
	if err != nil {
		return nil, &Error{Text: err.Error()}, 0
	}
	request.Header.Set("Anthropic-Version", version)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	answer, err := c.HTTP.Do(request) //nolint:bodyclose // the caller does
	if err != nil {
		var failed *net.OpError
		return nil, &Error{Text: short(err.Error()), NotSent: errors.As(err, &failed) && failed.Op == "dial"}, 0
	}
	if answer.StatusCode == http.StatusOK {
		return answer, nil, 0
	}
	defer answer.Body.Close()
	var found struct {
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if text, err := io.ReadAll(io.LimitReader(answer.Body, 1<<20)); err != nil || json.Unmarshal(text, &found) != nil {
		found.Error.Message = "no readable reason"
	}
	seconds, _ := strconv.Atoi(answer.Header.Get("Retry-After"))
	return nil, &Error{Status: answer.StatusCode, Type: short(found.Error.Type), Text: short(found.Error.Message),
		NotSent: answer.Header.Get(broker.NotSent) != ""}, time.Duration(max(0, min(seconds, 86400))) * time.Second
}

func short(text string) string {
	if runes := []rune(text); len(runes) > 300 {
		return string(runes[:300])
	}
	return text
}

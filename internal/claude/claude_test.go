package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/model"
)

// The last version in Python wrote down the cases in testdata. They are fixed examples now and must not change.
func TestReadsStreamsAsRecorded(t *testing.T) {
	data, err := os.ReadFile("testdata/streams.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Stream, Stop string
		Content            []any
		Usage              model.Usage
	}
	if err := json.Unmarshal(data, &cases); err != nil || len(cases) < 7 {
		t.Fatal(err, len(cases))
	}
	for _, one := range cases {
		got, err := readStream(strings.NewReader(one.Stream))
		if err != nil {
			t.Error(one.Name, err)
			continue
		}
		var message struct{ Content []any }
		if err := json.Unmarshal(got.Data, &message); err != nil || !reflect.DeepEqual(message.Content, one.Content) {
			t.Errorf("%s: %s\nwant %v", one.Name, got.Data, one.Content)
		}
		if got.Stop != one.Stop || got.Usage != one.Usage {
			t.Errorf("%s: %q %+v", one.Name, got.Stop, got.Usage)
		}
		// Wherever it breaks off, nobody takes it for an answer, and what is paid counts.
		for end := 0; end < len(one.Stream)-30; end += 5 {
			part, err := readStream(strings.NewReader(one.Stream[:end]))
			if err == nil || part == nil || part.Data != nil {
				t.Fatalf("%s: an answer from %d bytes: %v", one.Name, end, err)
			}
			if end > strings.Index(one.Stream, "ping") && part.Usage.Input == 0 {
				t.Fatalf("%s: nothing is paid after %d bytes", one.Name, end)
			}
		}
	}
}

func TestBadStreams(t *testing.T) {
	const start = `data: {"type":"message_start","message":{"type":"message","role":"assistant","usage":{"input_tokens":9,"output_tokens":1}}}` + "\n"
	const end = `data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":5}}` + "\n" + `data: {"type":"message_stop"}` + "\n"
	for _, stream := range []string{
		"", end, "data: x\n", start + `data: {"type":"error","error":{"type":"overloaded_error","message":"later"}}` + "\n",
		`data: {"type":"message_start"}` + "\n" + end, `data: {"type":"message_start","message":{"usage":5}}` + "\n" + end,
		start + `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"x"}}` + "\n" + end,
		start + `data: {"type":"content_block_start","index":1,"content_block":{"type":"text"}}` + "\n" + end,
		start + `data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use"}}` + "\n" +
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"a\""}}` + "\n" + end,
		start + `data: {"type":"message_stop"}` + "\n",
	} {
		if got, err := readStream(strings.NewReader(stream)); err == nil || got.Data != nil {
			t.Errorf("%q is an answer", stream)
		}
	}
	// The API tells the output only at the end, so the text that has come counts.
	got, _ := readStream(strings.NewReader(start + `data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n" +
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"` + strings.Repeat("x", 300) + `"}}` + "\n"))
	if got.Usage != (model.Usage{Input: 9, Output: 100}) {
		t.Errorf("%+v", got.Usage)
	}
}

const message = `{"type":"message","role":"assistant","content":[],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":2}}`

type reply struct {
	status int
	after  string
	body   string
}

// api answers with one reply after the other, and keeps the requests.
func api(t *testing.T, replies ...reply) (*Client, *[]string, *[]time.Duration) {
	t.Helper()
	var asked []string
	var waited []time.Duration
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		asked = append(asked, fmt.Sprintf("%s %s %s", r.Method, r.URL.Path, body))
		if r.Header.Get("Anthropic-Version") != version || r.Header.Get("X-Api-Key") != "" {
			t.Errorf("%v", r.Header)
		}
		next := replies[0]
		if len(replies) > 1 {
			replies = replies[1:]
		}
		if next.after != "" {
			w.Header().Set("Retry-After", next.after)
		}
		w.WriteHeader(next.status)
		_, _ = io.WriteString(w, next.body)
	}))
	t.Cleanup(server.Close)
	return &Client{HTTP: server.Client(), URL: server.URL, wait: func(_ context.Context, pause time.Duration) error {
		waited = append(waited, pause)
		return nil
	}}, &asked, &waited
}

func TestTriesAgain(t *testing.T) {
	ok := reply{200, "", "data: " + `{"type":"message_start","message":` + message + "}\n" + `data: {"type":"message_stop"}` + "\n"}
	busy := reply{529, "", `{"type":"error","error":{"type":"overloaded_error","message":"busy"}}`}
	client, asked, waited := api(t, busy, reply{429, "7", "{}"}, reply{502, "", "<html>"}, ok)
	got, err := client.Send(t.Context(), []byte(`{"model":"m"}`))
	if err != nil || got.Stop != "end_turn" || len(*asked) != 4 || (*asked)[3] != `POST /v1/messages {"stream":true,"model":"m"}` {
		t.Fatal(got, err, *asked)
	}
	if w := *waited; w[0] > 500*time.Millisecond || w[1] != 7*time.Second || w[2] < time.Second || w[2] > 2*time.Second {
		t.Error(w)
	}
	for _, one := range []struct {
		reply
		times     int
		temporary bool
	}{
		{busy, attempts, true}, {reply{429, "3600", "{}"}, 1, true}, // somebody else can use the time
		{reply{400, "", `{"error":{"type":"invalid_request_error","message":"no"}}`}, 1, false}, {reply{401, "", ""}, 1, false},
	} {
		client, asked, _ := api(t, one.reply)
		var failed *Error
		if _, err := client.Send(t.Context(), []byte(`{"model":"m"}`)); !errors.As(err, &failed) || failed.Status != one.status ||
			failed.Temporary() != one.temporary || len(*asked) != one.times {
			t.Error(one, err, len(*asked))
		}
	}
	client.URL = "http://127.0.0.1:1"
	var failed *Error
	if _, err := client.Send(t.Context(), []byte(`{"model":"m"}`)); !errors.As(err, &failed) || !failed.Temporary() || !failed.NotSent {
		t.Error(err)
	}
	if _, err := client.Send(t.Context(), []byte(`[]`)); err == nil {
		t.Error("no object")
	}
}

func TestBatches(t *testing.T) {
	ctx := t.Context()
	client, asked, _ := api(t, reply{200, "", `{"id":"msgbatch_1","processing_status":"in_progress"}`})
	if id, err := client.CreateBatch(ctx, []byte(`{"model":"m"}`)); id != "msgbatch_1" || err != nil {
		t.Error(id, err)
	}
	if ended, err := client.Ended(ctx, "msgbatch_1"); ended || err != nil {
		t.Error(ended, err)
	}
	if ended, err := client.Cancel(ctx, "msgbatch_1"); ended || err != nil {
		t.Error(ended, err)
	}
	want := []string{`POST /v1/messages/batches {"requests":[{"custom_id":"review","params":{"model":"m"}}]}`,
		"GET /v1/messages/batches/msgbatch_1 ", "POST /v1/messages/batches/msgbatch_1/cancel "}
	if !reflect.DeepEqual(*asked, want) {
		t.Error(*asked)
	}
	client, asked, _ = api(t, reply{500, "", ""})
	if _, err := client.CreateBatch(ctx, []byte(`{"model":"m"}`)); err == nil || len(*asked) != 1 {
		t.Error("a batch that may exist is ordered again", len(*asked))
	}
	for _, id := range []string{"", "../messages", "a/b", "a?b", "a/cancel/cancel"} {
		_, result := client.Result(ctx, id)
		_, cancelled := client.Cancel(ctx, id)
		if result == nil || cancelled == nil || len(*asked) != 1 {
			t.Errorf("%q is an ID", id)
		}
	}
	for body, want := range map[string]Result{
		`{"custom_id":"review","result":{"type":"succeeded","message":` + message + `}}`:                                                      {Message: &Message{json.RawMessage(message), "end_turn", model.Usage{Input: 1, Output: 2}}},
		`{"custom_id":"review","result":{"type":"errored","error":{"type":"error","error":{"type":"invalid_request_error","message":"no"}}}}`: {Failed: "invalid_request_error: no"},
		`{"custom_id":"review","result":{"type":"canceled"}}`:                                                                                 {}, `{"custom_id":"review","result":{"type":"expired"}}`: {},
	} {
		client, _, _ := api(t, reply{200, "", body})
		if got, err := client.Result(ctx, "b"); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v %v", body, got, err)
		}
	}
	for _, body := range []string{"", "{}", `{"custom_id":"x","result":{"type":"expired"}}`, `{"custom_id":"review","result":{"type":"new"}}`, `{"custom_id":"review","result":{"type":"succeeded","message":{}}}`} {
		client, _, _ := api(t, reply{200, "", body})
		if got, err := client.Result(ctx, "b"); err == nil {
			t.Errorf("%s: %+v", body, got)
		}
	}
}

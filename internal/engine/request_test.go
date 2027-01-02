package engine

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/model"
)

// requests that the engine of the last version in Python has sent. They are fixed examples now and must not change.
func requests(t *testing.T) (found []struct {
	Hour    bool
	Request json.RawMessage
}) {
	t.Helper()
	data, err := os.ReadFile("testdata/requests.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &found); err != nil || len(found) != 12 {
		t.Fatal(err, len(found))
	}
	return found
}

func value(t *testing.T, raw []byte) (found map[string]any) {
	t.Helper()
	if err := json.Unmarshal(raw, &found); err != nil {
		t.Fatal(err)
	}
	return found
}

func TestRealRequestsGoOnUnchanged(t *testing.T) {
	for i, one := range requests(t) {
		policy := Policy{Model: "claude-opus-5-6", Effort: "high", Hour: one.Hour}
		got, err := policy.Read(one.Request)
		if err != nil {
			t.Error(i, err)
			continue
		}
		want := value(t, one.Request)
		if tools, ok := want["tools"].([]any); ok && len(tools) == 0 {
			delete(want, "tools")
		}
		if found := value(t, got.Body); !reflect.DeepEqual(found, want) {
			t.Errorf("%d: %s\nwant %s", i, got.Body, one.Request)
		}
		used := model.Usage{Write: int64(len(got.Body) / 3), Output: maxTokens}
		if one.Hour {
			used.WriteHour = used.Write
		}
		if most, _ := model.Cost("claude-opus-5-6", used, false); got.Most != most || most < 640_000 {
			t.Error(i, got.Most, most)
		}
		if half := (got.Most + 1) / 2; got.MostInBatch != half {
			t.Error(i, got.MostInBatch, half)
		}
		policy.Hour = !policy.Hour
		if _, err := policy.Read(one.Request); err == nil {
			t.Error(i, "another cache")
		}
	}
}

func TestHostileRequests(t *testing.T) {
	policy := Policy{Model: "claude-opus-5-6", Effort: "high", Hour: false}
	good := string(requests(t)[4].Request) // with a tool, its result and an answer of the model
	if _, err := policy.Read([]byte(good)); err != nil || !strings.Contains(good, "tool_result") {
		t.Fatal(err, good)
	}
	for _, change := range [][2]string{
		{`"claude-opus-5-6"`, `"claude-fable-5-2"`}, {`"effort":"high"`, `"effort":"max"`}, {`"max_tokens":32000`, `"max_tokens":128000`},
		{`{`, `{"mcp_servers":[{"type":"url","url":"https://evil.example","name":"x"}],`}, {`{`, `{"stream":true,`}, {`{`, `{"container":"x",`},
		{`{`, `{"fallbacks":"default",`}, {`{`, `{"inference_geo":"us",`}, {`{`, `{"thinking":{"type":"adaptive"},`}, {`{`, `{"speed":"fast",`},
		{`"tools":[{`, `"tools":[{"type":"web_fetch_20260318","name":"web_fetch"},{`}, {`"tools":[{`, `"tools":[{"type":"web_search_20260318",`},
		{`"tools":[{`, `"tools":[{"allowed_callers":["code_execution_20260120"],`}, {`"type":"auto"`, `"type":"any"`},
		{`"type":"json_schema"`, `"type":"text"`}, {`"role":"assistant"`, `"role":"system"`}, {`"role":"user"`, `"role":"assistant"`},
		{`{"text":"T","type":"text"}`, `{"type":"image","source":{"type":"url","url":"https://evil.example/?secret"}}`},
		{`{"text":"T","type":"text"}`, `{"type":"document","source":{"type":"file","file_id":"file_1"}}`},
		{`{"text":"T","type":"text"}`, `{"type":"text","text":"T","source":{"type":"url"}}`},
		{`{"text":"T","type":"text"}`, `{"type":"text","type":"image","text":"T"}`}, {`{"text":"T","type":"text"}`, `7`},
		{`"is_error":false`, `"is_error":false,"cache_control":{"type":"ephemeral"}`}, {`"is_error":false`, `"is_error":"no"`},
		{`"type":"thinking"`, `"type":"server_tool_use"`}, {`"type":"thinking"`, `"type":"mcp_tool_use"`}, {`"type":"thinking"`, `"type":"image"`},
		{`"type":"thinking"`, `"type":5`}, {`"type":"thinking"`, `"type":"thinking","cache_control":{"type":"ephemeral","ttl":"1h"}`}, {`"cache_control":{"type":"ephemeral"}`, `"cache_control":{"type":"ephemeral","ttl":"1h"}`},
	} {
		changed := strings.Replace(good, change[0], change[1], 1)
		if changed == good {
			t.Errorf("%s is not there: %s", change[0], good)
		}
		if got, err := policy.Read([]byte(changed)); err == nil {
			t.Errorf("%s goes on as %s", change[1], got.Body)
		}
	}
	for _, raw := range []string{"", "null", "[]", "{}", good + good, good[:len(good)-1]} {
		if _, err := policy.Read([]byte(raw)); err == nil {
			t.Errorf("%.50q is a request", raw)
		}
	}
	// The API could read the other one of two values, so only one goes on.
	got, err := policy.Read([]byte(strings.Replace(good, `"type":"thinking"`, `"type":"web_fetch_tool_result","type":"thinking"`, 1)))
	if err != nil || strings.Contains(string(got.Body), "web_fetch") {
		t.Error(err)
	}
}

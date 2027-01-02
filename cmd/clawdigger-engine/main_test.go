package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/analysers"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/recipe"
)

func TestMain(m *testing.M) {
	if code, known := analysers.Tool(os.Args[1:], os.Stdout, os.Stderr); known {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

const key = "sk-invented"

// api answers like the one of Claude. Every answer costs 1000 tokens of output, which are 0.01 $.
func api(t *testing.T, answers ...string) *[]string {
	t.Helper()
	asked := &[]string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		*asked = append(*asked, string(body))
		if r.Header.Get("X-Api-Key") != key || len(answers) == 0 {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"type":"authentication_error","message":"no"}}`)
			return
		}
		text, _ := json.Marshal(answers[0])
		answers = answers[1:]
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []string{
			`{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"x","content":[],"stop_reason":null,"usage":{"input_tokens":0,"output_tokens":1}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`, `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":` + string(text) + `}}`,
			`{"type":"content_block_stop","index":0}`, `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1000}}`, `{"type":"message_stop"}`,
		} {
			fmt.Fprintf(w, "data: %s\n\n", event)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("ANTHROPIC_BASE_URL", server.URL)
	t.Setenv("ANTHROPIC_API_KEY", key)
	return asked
}

// @relation(REV-023, scope=function)
func TestDryRun(t *testing.T) {
	data := func(text string) *string { return &text }
	folder, names := recipe.Build(t, []recipe.Commit{{Files: []recipe.File{{Path: "a.py", Data: data("a = 1\n")}}}, {Files: []recipe.File{{Path: "b.py", Data: data("b = 1\n")}}, Parents: []int{0}}})
	out, description := filepath.Join(t.TempDir(), "x", "out"), filepath.Join(t.TempDir(), "d.md")
	if err := os.WriteFile(description, []byte("It adds b."), 0o600); err != nil {
		t.Fatal(err)
	}
	const nothing = `{"findings":[],"decisions":[],"earlier":[]}`
	found := strings.Replace(nothing, "[]", `[{"kind":"defect","rule":"COR-01","severity":"high","path":"b.py","line":1,"title":"T","text":"Text","analyser":""}]`, 1)
	kept := strings.Replace(nothing, `"decisions":[]`, `"decisions":[{"number":1,"decision":"keep","reason":""}]`, 1)
	usual := []string{"--repo", folder, "-base", names[0], "--head", names[1], "-output", out}
	for _, one := range []struct {
		more    []string
		answers []string
		code    int
		said    string // of both outputs
		asked   int
	}{
		{nil, []string{found, nothing, nothing, kept}, 0, "1 findings, 0 dropped, 0.04 $. See " + out + "/review.md\n", 4},
		{[]string{"--principles", "--rules", "vhdl", "kicad", "--language", "German", "-description", description}, []string{found, nothing, kept}, 0, "1 findings, 0 dropped, 0.03 $.", 3},
		{[]string{"-max-cost", "0.01"}, []string{found}, 1, "clawdigger: cost limit of 0.01 $ reached. It cost 0.01 $.\n", 1},
		{nil, nil, 1, "clawdigger: the Claude API answers 401 authentication_error: no. It cost 0.00 $.\n", 1},
		{[]string{"-output", description}, []string{nothing, nothing, nothing}, 2, "The review cost 0.03 $.", 3},
		{[]string{"-head", "gone"}, nil, 2, "clawdigger: fatal: Needed a single revision\n", 0},
		{[]string{"-description", "gone"}, nil, 2, "clawdigger: open gone: ", 0}, {[]string{"-model", "x"}, nil, 2, "-model is one of claude-sonnet-5-6, ", 0}, {[]string{"-effort", "x"}, nil, 2, "-effort is one of low, ", 0},
		{[]string{"-rules", "kicad", "x"}, nil, 2, "unknown: x, possible: kicad, ", 0}, {[]string{"-head", ""}, nil, 2, "-base and -head are needed", 0}, {[]string{"x"}, nil, 2, "unknown argument x", 0}, {[]string{"-h"}, nil, 0, "Publishes nothing.", 0},
	} {
		asked := api(t, one.answers...)
		var said strings.Builder
		if code := dryRun(t.Context(), append(usual, one.more...), &said, &said); code != one.code || !strings.Contains(said.String(), one.said) || len(*asked) != one.asked || strings.Contains(said.String(), key) {
			t.Errorf("%v: %d after %d requests, %s", one.more, code, len(*asked), &said)
		}
		if one.more != nil && one.more[0] == "--principles" && len(*asked) == 3 {
			if first := (*asked)[0]; strings.Contains(first, "CC-RED-01") || !strings.Contains(first, "It adds b.") || !strings.Contains(first, "Write in German") || strings.Contains(first, "switched on the following") {
				t.Error("the options have no effect")
			}
		}
	}
	text, err := os.ReadFile(filepath.Join(out, "review.md"))
	if err != nil || !strings.Contains(string(text), "### [high] T") {
		t.Error(string(text), err)
	}
	var result struct {
		Verdict  string
		Findings []struct{ Title string }
	}
	if raw, err := os.ReadFile(filepath.Join(out, "review.json")); err != nil || json.Unmarshal(raw, &result) != nil || result.Verdict != "open" || len(result.Findings) != 1 {
		t.Errorf("%+v %v", result, err)
	}
	t.Setenv("ANTHROPIC_API_KEY", "")
	var said strings.Builder
	if code := dryRun(t.Context(), usual, &said, &said); code != 2 || said.String() != "clawdigger: ANTHROPIC_API_KEY is missing\n" {
		t.Error(code, said.String())
	}
}

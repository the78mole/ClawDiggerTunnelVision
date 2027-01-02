package translate

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/engine"
)

var policy = engine.Policy{Model: "claude-haiku-5-5", Effort: "medium", Small: true}

func TestTexts(t *testing.T) {
	all := []string{"{} open", "Fixed with commit {}", "`{}` starts it all the same.", "new"}
	var asked string
	answer := func(stop, text string) func(context.Context, *engine.Request) (*engine.Answer, error) {
		return func(_ context.Context, request *engine.Request) (*engine.Answer, error) {
			asked = string(request.Body)
			raw, _ := json.Marshal(map[string]any{"stop_reason": stop, "content": []any{map[string]string{"type": "thinking"}, map[string]string{"type": "text", "text": text}}})
			return &engine.Answer{Message: raw}, nil
		}
	}
	found, err := Texts(t.Context(), policy, answer("end_turn", `{"texts":[{"number":0,"text":" ouverts : {0} "},{"number":1,"text":"<b>{0}</b>"},{"number":3,"text":"nouveau"},{"number":9,"text":"x"},{"number":-1,"text":"x"}]}`), "French", all)
	want := map[string]string{"{} open": "ouverts : {0}", "Fixed with commit {}": "Fixed with commit {}", all[2]: all[2], "new": "nouveau"}
	if err != nil || !reflect.DeepEqual(found, want) {
		t.Errorf("%v %v", found, err)
	}
	if _, err := policy.Read([]byte(asked)); err != nil || !strings.Contains(asked, "into French") || !strings.Contains(asked, `{0} open`) {
		t.Error("the same rules hold for our own requests", err, asked)
	}
	for _, send := range []func(context.Context, *engine.Request) (*engine.Answer, error){
		answer("max_tokens", `{"texts":[]}`), answer("refusal", ""), answer("end_turn", "x"),
		func(context.Context, *engine.Request) (*engine.Answer, error) { return nil, engine.Refused("limit") },
	} {
		if found, err := Texts(t.Context(), policy, send, "French", all); err == nil {
			t.Error(found)
		}
	}
	var refused engine.Refused
	if _, err := Texts(t.Context(), policy, func(context.Context, *engine.Request) (*engine.Answer, error) { return nil, engine.Refused("x") }, "French", all); !errors.As(err, &refused) {
		t.Error(err)
	}
}

func TestWhatFits(t *testing.T) {
	for _, one := range []struct {
		text, translated string
		want             bool
	}{
		{"{0} of {1}", "{1} von {0}", true}, {"{0} of {1}", "{0} von {0}", false}, {"{0} of {1}", "von", false}, {"new", "", false}, {"new", "{0}", false},
		{"new", "a\nb", false}, {"new", "<b>", false}, {"new", "@mole", false}, {"new", "see https://x", false}, {"new", `a\b`, false}, {"new", "[a]", false}, {"new", "a|b", false}, {"new", "`a`", false},
		{"new", `"neu"`, false}, {"new", strings.Repeat("x", 50), false}, {"`{0}` starts it.", "`{0}` startet es.", true}, {"`{0}` starts it.", "{0} startet es.", false},
		{"Written by [ClawDigger]({0}).", "Von [ClawDigger]({0}).", true}, {"Written by [ClawDigger]({0}).", "Von [Anderer]({0}).", false},
		{`needs "Checks: write"`, `braucht "Checks: write"`, true}, {`needs "Checks: write"`, `braucht "Prüfungen: schreiben"`, false},
	} {
		if got := fits(one.text, one.translated); got != one.want {
			t.Errorf("%q, %q: %v", one.text, one.translated, got)
		}
	}
}

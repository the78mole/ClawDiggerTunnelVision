package worker

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/publish"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
)

func said(stop string, content any) string {
	if stop == "end_turn" {
		text, _ := json.Marshal(content)
		content = []any{map[string]any{"type": "text", "text": string(text)}}
	}
	message, _ := json.Marshal(map[string]any{"id": "m", "type": "message", "role": "assistant", "model": "x", "content": content, "stop_reason": stop,
		"usage": map[string]int{"input_tokens": 1, "output_tokens": 1000, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 0}})
	return string(message)
}

// The whole way with the real engine and the real analysers in their containers, which tests/engine.sh starts. Only the platform
// and the model are invented.
//
// @relation(REV-903, REV-022, REV-108, scope=function)
func TestRealEngine(t *testing.T) {
	socket := os.Getenv("CLAWDIGGER_ENGINE")
	if socket == "" {
		t.Skip("see tests/engine.sh")
	}
	w := begin(t, "")
	w.engine = socket
	w.Settings.Checkers = os.Getenv("CLAWDIGGER_CHECKERS")
	w.commit("main", map[string]string{".clawdigger.yml": "clean_code: {enabled: false}\n"})
	type object = map[string]any
	none := object{"findings": []any{}, "decisions": []any{}, "earlier": []any{}}
	found := object{"findings": []any{object{"kind": "defect", "rule": "COR-01", "severity": "high", "path": "b.py", "line": 1, "title": "ä <b>", "text": "Text",
		"analyser": ""}}, "decisions": []any{}, "earlier": []any{}}
	kept := object{"findings": []any{}, "earlier": []any{}, "decisions": []any{object{"number": 1, "decision": "keep", "reason": "b.py:1", "severity": "low",
		"path": "b.py", "line": 1, "title": "New", "text": "New text"}}}
	w.answers = []string{
		said("tool_use", []any{object{"type": "thinking", "thinking": "", "signature": "eA=="}, object{"type": "tool_use", "id": "t1", "name": "read_file",
			"input": object{"path": "a.py", "first_line": 1, "last_line": 9}}}),
		said("end_turn", found),
	}
	job := w.add(nil)
	w.next()
	w.state("waiting", "busy", "") // in the middle of the review
	w.now = w.now.Add(retries[0])
	described := said("end_turn", object{"summary": "It adds.", "parts": []any{object{"title": "New", "text": "Look.", "files": []any{"b.py", "gone.py"}}}})
	w.answers = []string{said("end_turn", none), said("end_turn", kept), described}
	w.next()
	w.state("done", "", "")
	if len(w.asked) != 6 || w.asked[2] != w.asked[3] { // the third was refused once
		t.Errorf("%d requests", len(w.asked))
	}
	if !strings.Contains(w.asked[1], `a = 1`) || !strings.Contains(w.asked[1], `"tool_use_id":"t1"`) {
		t.Error("the tool has not read the file", w.asked[1])
	}
	if cost, err := w.Store.Cost(t.Context(), job); cost != 4*10_000+500 || err != nil { // the small model is cheaper
		t.Error(cost, err)
	}
	if !strings.Contains(w.asked[0], "b.py:2 ruff F401: ") {
		t.Error("the analysers have not run")
	}
	// The next push: the finding is fixed, and nothing of the first review is left in the container.
	w.pull.Head = w.commit("work", map[string]string{"b.py": "a = 2\n"})
	var guide publish.Described
	post := w.post()
	var review publish.Review
	if post == nil || json.Unmarshal(post.Data, &review) != nil || len(review.Reports) != 1 || review.Reports[0].Tool != "ruff" || review.Reports[0].State != "ran" {
		t.Errorf("the reports of the analysers are %+v", review.Reports)
	}
	if post == nil || json.Unmarshal([]byte(post.Guide), &guide) != nil || guide.Summary != "It adds." || len(guide.Parts) != 1 || len(guide.Parts[0].Files) != 1 ||
		guide.Model != "claude-haiku-5-5" || guide.Usage.Output != 1000 {
		t.Errorf("%+v", post)
	}
	if err := w.Store.WriteAgain(t.Context(), job, 5, true, w.now); err != nil {
		t.Fatal(err)
	}
	w.answers = []string{said("end_turn", object{"summary": "Anew.", "parts": []any{}})}
	w.next()
	if post := w.post(); post == nil || !strings.Contains(post.Guide, "Anew.") || !strings.Contains(w.asked[6], "+import os") {
		t.Errorf("%+v", post)
	}
	w.answers = []string{said("end_turn", none), said("end_turn", none), described}
	second, head := w.add(nil), w.pull.Head
	w.next()
	var data struct{ Head, Base string }
	w.pull.Head = w.commit("work", nil)
	w.add(nil)
	next, err := w.Store.Claim(t.Context(), w.now, time.Hour)
	if err != nil || next == nil {
		t.Fatal(next, err)
	}
	before, err := w.Store.Before(t.Context(), next)
	if err != nil || before == nil {
		t.Fatal(before, err)
	}
	if err := json.Unmarshal(before.Data, &data); err != nil || before.Job != second || data.Head != head || data.Base == "" {
		t.Error(before.Job, string(before.Data), err)
	}
	if last := w.asked[len(w.asked)-1]; !strings.Contains(fmt.Sprint(w.asked[7:]), "ä \\u003cb\\u003e") {
		t.Error("the engine does not know the finding of the first review", last)
	}
}

// The same for a whole repository: count, review every part, and combine.
//
// @relation(REV-052, REV-120, REV-903, scope=function)
func TestRealEngineWithAWholeRepository(t *testing.T) {
	socket := os.Getenv("CLAWDIGGER_ENGINE")
	if socket == "" {
		t.Skip("see tests/engine.sh")
	}
	w := begin(t, "")
	w.engine = socket
	w.Settings.Checkers = os.Getenv("CLAWDIGGER_CHECKERS")
	w.commit("main", map[string]string{".clawdigger.yml": "clean_code: {enabled: false}\n", "b.py": strings.Repeat("b = 1\n", 1990), "c.py": strings.Repeat("c = 1\n", 50),
		"x.lock": "locked-content\n", "large.txt": strings.Repeat("x", 500_000) + "\n"})
	type object = map[string]any
	none := object{"findings": []any{}, "decisions": []any{}, "earlier": []any{}}
	found := object{"findings": []any{object{"kind": "defect", "rule": "SEC-01", "severity": "high", "path": "b.py", "line": 1, "title": "A hole", "text": "Text", "analyser": ""}},
		"decisions": []any{}, "earlier": []any{}}
	kept := object{"findings": []any{}, "earlier": []any{}, "decisions": []any{object{"number": 1, "decision": "keep", "reason": "b.py:1", "severity": "high",
		"security": true}}}
	job := w.whole(store.Start{})
	parts, err := w.Store.Parts(t.Context(), job)
	if err != nil || len(parts) != 2 || parts[0].Lines+parts[1].Lines < 2040 || parts[0].Estimate == 0 {
		t.Fatalf("%+v %v", parts, err)
	}
	w.answers = []string{said("end_turn", found), said("end_turn", none), said("end_turn", kept)}
	w.next()
	w.stands("done open", "waiting", "")
	w.answers = []string{said("end_turn", none), said("end_turn", none)}
	w.next()
	w.stands("done done", "waiting", "")
	w.next()
	w.stands("done done", "done", "")
	var review publish.Review
	post := w.post()
	if post == nil || json.Unmarshal(post.Data, &review) != nil || len(review.Findings) != 1 || review.Findings[0].Title != "A hole" || !review.Findings[0].Confidential() ||
		review.Parts.Done != 2 || review.Parts.Total != 2 || len(review.LeftOut) != 1 || review.Usage.Calls != 5 {
		t.Errorf("%+v", review)
	}
	if all := strings.Join(w.asked, ""); len(w.asked) != 5 || strings.Contains(all, "locked-content") || !strings.Contains(all, "c = 1") {
		t.Error("requests", len(w.asked))
	}
}

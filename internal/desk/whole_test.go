package desk

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
)

// offer counts the files of a/fixed, whose parts cost so many dollars.
func (w *world) offer(dollars ...store.Money) int64 {
	w.Helper()
	status, text := w.order(`"name":"estimate","repository":"a/fixed"`)
	var job int64
	if _, after, found := strings.Cut(text, `"job":`); status != 200 || !found {
		w.Fatal(status, text)
	} else if _, err := fmt.Sscanf(after, "%d", &job); err != nil {
		w.Fatal(text)
	}
	held, err := w.store.Claim(w.Context(), w.now, time.Minute)
	if held == nil || err != nil || held.Job != job || held.Head != "newest" || held.Number != 0 {
		w.Fatal(held, err)
	}
	var parts []store.Part
	for _, one := range dollars {
		parts = append(parts, store.Part{Lines: 100, Files: []string{"a.py"}, Estimate: one * store.Dollar})
	}
	if err := w.store.Offer(w.Context(), held.Lease, "claude-sonnet-5-6", parts, nil); err != nil {
		w.Fatal(err)
	}
	return job
}

// @relation(REV-074, REV-075, scope=function)
func TestStartAWholeRepository(t *testing.T) {
	w := begin(t)
	in := func(hours float64) int64 { return w.now.Add(time.Duration(hours * float64(time.Hour))).Unix() }
	for _, one := range []struct{ more, answer string }{
		{``, "cost 3.00 $"}, {`,"batch":true`, "cost 1.50 $"}, {`,"max_dollars":3`, "cost 3.00 $"}, {`,"max_dollars":2.99`, "above max_dollars"},
		{`,"batch":true,"max_dollars":1.5`, "cost 1.50 $"}, {fmt.Sprintf(`,"start_at":%d`, in(-5)), "ordered"}, {fmt.Sprintf(`,"start_at":%d`, in(23)), "ordered"},
		{fmt.Sprintf(`,"start_at":%d`, in(25)), "within a day"}, {fmt.Sprintf(`,"finish_by":%d`, in(5)), "only for the Batch API"},
		{fmt.Sprintf(`,"batch":true,"finish_by":%d`, in(5)), "ordered"}, {fmt.Sprintf(`,"batch":true,"finish_by":%d`, in(-1)), "within a day"},
		{fmt.Sprintf(`,"batch":true,"start_at":%d,"finish_by":%d`, in(6), in(5)), "within a day"}, {fmt.Sprintf(`,"batch":true,"finish_by":%d`, in(25)), "within a day"},
		{`,"start_at":9223372036854775807`, "within a day"}, {`,"batch":true,"finish_by":9223372036854775807`, "within a day"}, {`,"max_dollars":-1`, "must say how much"},
	} {
		job := w.offer(1, 2)
		_, answer := w.order(fmt.Sprintf(`"name":"start","number":%d%s`, job, one.more))
		if !strings.Contains(answer, one.answer) {
			t.Errorf("%s: %s", one.more, answer)
		}
		isOrdered := strings.Contains(answer, "ordered")
		if found, err := w.store.WholeJob(t.Context(), job); err != nil || (found.State == "waiting") != isOrdered {
			t.Errorf("%s: %+v %v", one.more, found, err)
		}
		if isOrdered {
			for _, name := range []string{`"name":"estimate","repository":"a/fixed"`, `"name":"continue","repository":"a/fixed"`} {
				if _, answer := w.order(name); !strings.Contains(answer, "waits or runs already") {
					t.Error(answer)
				}
			}
			if _, answer := w.order(fmt.Sprintf(`"name":"start","number":%d`, job)); !strings.Contains(answer, "does not wait for a start") {
				t.Error(answer)
			}
		}
		if _, answer := w.order(fmt.Sprintf(`"name":"stop","number":%d,"at_once":true`, job)); !strings.Contains(answer, "What is finished stays") {
			t.Error(answer)
		}
		w.now = w.now.Add(time.Second)
		if held, err := w.store.Claim(t.Context(), w.now, time.Minute); err != nil {
			t.Fatal(err)
		} else if held != nil {
			if err := w.store.Finish(t.Context(), held.Lease, "skipped", "x"); err != nil {
				t.Fatal(err)
			}
		}
		if _, answer := w.order(fmt.Sprintf(`"name":"stop","number":%d`, job)); !strings.Contains(answer, string(missing)) && !strings.Contains(answer, "does not exist") {
			t.Error(answer)
		}
	}
	if _, answer := w.order(`"name":"continue","repository":"a/fixed"`); !strings.Contains(answer, "has left nothing") {
		t.Error(answer)
	}
	w.pull.RepositoryNumber = 9 // somebody else has the name
	if status, answer := w.order(`"name":"estimate","repository":"a/fixed"`); status == 200 {
		t.Error(answer)
	}
}

// @relation(REV-099, REV-100, scope=function)
func TestTokenStartsAWholeRepository(t *testing.T) {
	w := begin(t)
	_, secret := w.token(all) // 5 $
	_, poor := w.token(`"api":"write","mcp":"none","everywhere":true,"budget":"0"`)
	_, other := w.token(`"api":"write","mcp":"none","repositories":["a/secret"],"budget":"5"`)
	if _, state, answer := w.act(poor, `"name":"estimate","repository":"a/fixed"`); state != "done" {
		t.Error("an estimate costs nothing", answer)
	}
	job := w.offer(4, 4)
	order := fmt.Sprintf(`"name":"start","number":%d`, job)
	for _, one := range []struct{ secret, more, answer string }{
		{secret, ``, "must say how much"}, {secret, `,"max_dollars":9`, "8.00 $, and 5.00 $ are left"}, {poor, `,"max_dollars":9`, "no budget"},
		{other, `,"max_dollars":9`, string(missing)},
	} {
		if _, state, answer := w.act(one.secret, order+one.more); state == "done" || !strings.Contains(answer, one.answer) {
			t.Errorf("%s: %s %s", one.more, state, answer)
		}
	}
	for _, name := range []string{"stop", "start"} {
		if _, _, answer := w.act(other, fmt.Sprintf(`"name":%q,"number":%d`, name, job+1000)); answer != string(missing) {
			t.Error("the answer tells whether it exists", answer)
		}
	}
	if _, _, answer := w.act(other, fmt.Sprintf(`"name":"stop","number":%d`, job)); answer != string(missing) {
		t.Error(answer)
	}
	if _, state, answer := w.act(secret, order+`,"max_dollars":4,"batch":true`); state != "done" {
		t.Error(answer)
	}
	// What is to come counts against the budget.
	if _, _, answer := w.act(secret, `"name":"review","repository":"a/fixed","number":5`); strings.Contains(answer, "used up") {
		t.Error("1 $ is left", answer)
	}
	if held, err := w.store.Claim(t.Context(), w.now, time.Minute); held == nil || err != nil {
		t.Fatal(err)
	}
	if held, err := w.store.Claim(t.Context(), w.now, time.Minute); held == nil || err != nil || held.Payer == "" || held.Way != "api" {
		t.Errorf("%+v %v", held, err)
	}
	if _, state, answer := w.act(secret, fmt.Sprintf(`"name":"stop","number":%d`, job)); state != "done" {
		t.Error(answer)
	}
}

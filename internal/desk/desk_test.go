package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/github"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
)

const url = "https://github.com"

type world struct {
	*testing.T
	*Desk
	now       time.Time
	pull      platform.Pull
	problem   error
	installed []platform.Installed
	unclear   []string
	others    []string
	api, web  http.Handler
}

func (w *world) Repositories(context.Context) (platform.Listing, error) {
	return platform.Listing{Found: w.installed, Failed: w.unclear, Others: w.others}, w.problem
}

func (w *world) NewestCommit(context.Context, string, string) (string, error) { return "base", nil }

func (w *world) DefaultCommit(context.Context, string) (string, error) { return "newest", w.problem }

func (w *world) Number(context.Context, string) (int64, error) { return w.pull.RepositoryNumber, nil }

func (w *world) Pull(context.Context, string, int) (platform.Pull, error) { return w.pull, w.problem }

func begin(t *testing.T) *world {
	t.Helper()
	s, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	w := &world{T: t, now: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC), pull: platform.Pull{Number: 5, RepositoryNumber: 1, Head: "abc", Open: true},
		installed: []platform.Installed{{Number: 1, Name: "a/fixed"}, {Number: 2, Name: "a/on"}, {Number: 3, Name: "a/secret"}}}
	settings := config.Settings{URL: url, Repositories: []string{"a/fixed"}, Password: &config.PasswordSignIn{Name: "admin"},
		GitHubSignIn: &config.GitHubSignIn{Accounts: []config.Account{{Name: "mole"}}}, Limits: config.Limits{MonthStartsOn: 1}}
	w.Desk = New(settings, w, w, s, func() time.Time { return w.now })
	w.api, w.web = w.API(), w.Web()
	if err := w.Search(t.Context()); err != nil {
		t.Fatal(err)
	}
	return w
}

// ask sends JSON, and gives the status and the answer.
func (w *world) ask(to http.Handler, method, path, secret, body string) (int, string) {
	w.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if secret != "" {
		request.Header.Set("Authorization", "Bearer "+secret)
	}
	answer := httptest.NewRecorder()
	to.ServeHTTP(answer, request)
	return answer.Code, strings.TrimSpace(answer.Body.String())
}

func (w *world) order(body string) (int, string) {
	w.Helper()
	return w.ask(w.web, "POST", "/v1/orders", "", `{"person":{"name":"admin","number":0},`+body+`}`)
}

// token of the admin, with the given rights.
func (w *world) token(rights string) (id, secret string) {
	w.Helper()
	status, text := w.ask(w.web, "POST", "/v1/tokens", "", `{"person":{"name":"admin","number":0},"name":"x","days":9,`+rights+`}`)
	var found struct{ ID, Secret string }
	if err := json.Unmarshal([]byte(text), &found); status != 200 || err != nil {
		w.Fatal(status, text)
	}
	return found.ID, found.Secret
}

// act orders something with a token over the API.
func (w *world) act(secret, body string) (status int, state, answer string) {
	w.Helper()
	status, text := w.ask(w.api, "POST", "/v1/actions", secret, `{"way":"api",`+body+`}`)
	var found struct{ State, Answer, Error string }
	if err := json.Unmarshal([]byte(text), &found); err != nil {
		w.Fatal(status, text)
	}
	return status, found.State, found.Answer + found.Error
}

const all = `"api":"write","mcp":"none","everywhere":true,"budget":"5"`

func (w *world) known(name string) store.Known {
	w.Helper()
	found, err := w.store.Known(w.Context(), url, name)
	if err != nil {
		w.Fatal(err)
	}
	return found
}

func TestPersonOrders(t *testing.T) {
	w := begin(t)
	for _, step := range []struct {
		order, want string
		status      int
	}{
		{`"name":"pause","repository":"a/on"`, "not active", 403},
		{`"name":"activate","repository":"A/on","quiet":true`, "is active", 200},
		{`"name":"activate","repository":"a/on"`, "active already", 403},
		{`"name":"pause","repository":"a/on"`, "is paused", 200},
		{`"name":"review","repository":"a/on","number":5`, "is paused", 403},
		{`"name":"resume","repository":"a/on"`, "is not paused", 200},
		{`"name":"deactivate","repository":"a/fixed"`, "only be paused", 403},
		{`"name":"deactivate","repository":"a/on"`, "not active any more", 200},
		{`"name":"review","repository":"a/fixed","number":5,"deep":true`, "review of commit abc is ordered", 200},
		{`"name":"review","repository":"a/fixed","number":0`, "no number", 403},
		{`"name":"review","repository":"a/fixed","number":99999999999`, "no number", 403},
		{`"name":"pause","repository":"a/unknown"`, "does not exist", 404},
		{`"name":"start","number":99`, "does not exist", 404},
		{`"name":"search"`, "up to date", 200},
		{`"name":"format"`, "not known", 403},
		{`"name":"pause","repository":"a/on","token":"x"`, "not readable", 400},
	} {
		if status, text := w.order(step.order); status != step.status || !strings.Contains(text, step.want) {
			t.Errorf("%s: %d %s", step.order, status, text)
		}
	}
	if latest, err := w.store.Latest(t.Context(), w.known("a/fixed").ID, 5); err != nil || latest == nil || !latest.Requested || !latest.Deep || latest.Head != "abc" {
		t.Errorf("%+v %v", latest, err)
	}
}

func TestOnlyPeopleWhoMaySignIn(t *testing.T) {
	w := begin(t)
	for _, who := range []string{`{"name":"","number":0}`, `{"name":"other","number":0}`, `{"name":"mole","number":7}`, `{"name":"admin","number":7}`, `{}`} {
		if status, text := w.ask(w.web, "POST", "/v1/orders", "", `{"person":`+who+`,"name":"pause","repository":"a/fixed"}`); status != 403 {
			t.Error(who, status, text)
		}
		for _, path := range []string{"/v1/tokens/list", "/v1/tokens/0123456789abcdef/revoke"} {
			if status, text := w.ask(w.web, "POST", path, "", `{"person":`+who+`}`); status != 404 {
				t.Error(who, path, status, text)
			}
		}
	}
	if _, text := w.ask(w.web, "POST", "/v1/sign-in", "", `{"name":"Mole","number":7}`); text != `{"allowed":true}` {
		t.Error(text)
	}
	if _, text := w.ask(w.web, "POST", "/v1/sign-in", "", `{"name":"mole","number":8}`); text != `{"allowed":false}` {
		t.Error("somebody has taken over the name", text)
	}
	if status, _ := w.ask(w.web, "POST", "/v1/orders", "", `{"person":{"name":"mole","number":7},"name":"pause","repository":"a/fixed"}`); status != 200 {
		t.Error("after the sign-in", status)
	}
	open := begin(t)
	open.settings.OpenToEveryone = true
	if status, _ := open.ask(open.web, "POST", "/v1/orders", "", `{"person":{},"name":"pause","repository":"a/fixed"}`); status != 200 {
		t.Error("the owner has opened it to everyone", status)
	}
}

func TestAPINeedsAToken(t *testing.T) {
	w := begin(t)
	id, secret := w.token(all)
	revoke := func() { w.ask(w.web, "POST", "/v1/tokens/"+id+"/revoke", "", `{"person":{"name":"admin"}}`) }
	for _, path := range []string{"GET /v1/token", "POST /v1/actions", "GET /v1/actions/x"} {
		method, path, _ := strings.Cut(path, " ")
		for _, wrong := range []string{"", "x", secret[:len(secret)-3] + "abc", id} {
			if status, text := w.ask(w.api, method, path, wrong, "{}"); status != 401 || text != `{"error":"This access token does not hold."}` {
				t.Error(path, status, text)
			}
		}
	}
	if status, text := w.ask(w.api, "GET", "/v1/token", secret, ""); status != 200 || !strings.Contains(text, `"api":"write"`) || strings.Contains(text, secret[30:]) {
		t.Error(status, text)
	}
	// What only the web page can do does not exist on this side, and the other way round.
	for _, path := range []string{"/v1/orders", "/v1/tokens", "/v1/sign-in", "/v1/access/a/fixed"} {
		if status, _ := w.ask(w.api, "POST", path, secret, "{}"); status != 404 && status != 405 {
			t.Error(path, status)
		}
	}
	if status, _ := w.ask(w.web, "POST", "/v1/actions", secret, "{}"); status != 404 {
		t.Error("an action without a token", status)
	}
	revoke()
	if status, _ := w.ask(w.api, "GET", "/v1/token", secret, ""); status != 401 {
		t.Error("holds after it was revoked", status)
	}
}

// @relation(REV-098, REV-099, REV-100, scope=function)
func TestRightsOfTokens(t *testing.T) {
	w := begin(t)
	_, reads := w.token(`"api":"read","mcp":"write","everywhere":true,"budget":"5"`)
	_, other := w.token(`"api":"none","mcp":"write","everywhere":true,"budget":"5"`)
	_, poor := w.token(`"api":"write","mcp":"none","everywhere":true,"budget":"0"`)
	_, some := w.token(`"api":"write","mcp":"none","repositories":["a/fixed"],"budget":"5"`)
	_, rich := w.token(all)
	const review = `"name":"review","repository":"a/fixed","number":5`
	for _, one := range []struct {
		secret, order string
		status        int
		state, want   string
	}{
		{reads, `"name":"pause","repository":"a/fixed"`, 403, "", "may only read"},
		{other, `"name":"pause","repository":"a/fixed"`, 404, "", "does not exist"},
		{poor, `"name":"pause","repository":"a/fixed"`, 200, "done", "is paused"},
		{poor, `"name":"resume","repository":"a/fixed"`, 403, "", "no budget"},
		{rich, `"name":"resume","repository":"a/fixed"`, 200, "done", "not paused"},
		{poor, review, 403, "", "no budget"},
		{poor, `"name":"activate","repository":"a/on"`, 403, "", "no budget"},
		{some, `"name":"activate","repository":"a/secret"`, 200, "refused", string(missing)},
		{some, `"name":"activate","repository":"a/nothing"`, 200, "refused", string(missing)}, // the same answer
		{rich, `"name":"activate","repository":"a/secret"`, 200, "done", "is active"},
		{some, `"name":"deactivate","repository":"a/secret"`, 200, "refused", string(missing)},
		{some, review, 200, "done", "review of commit abc is ordered"},
	} {
		if status, state, answer := w.act(one.secret, one.order); status != one.status || state != one.state || !strings.Contains(answer, one.want) {
			t.Errorf("%s: %d %s %s", one.order, status, state, answer)
		}
	}
	if status, text := w.ask(w.api, "GET", "/v1/repositories?way=api", some, ""); status != 200 || strings.Count(text, `"name"`) != 1 || !strings.Contains(text, `"name":"a/fixed"`) {
		t.Error(status, text)
	}
	if status, text := w.ask(w.api, "POST", "/v1/actions", rich, `{"way":"web","name":"search"}`); status != 404 {
		t.Error("an unknown way", status, text)
	}
}

func TestResultsBelongToTheirToken(t *testing.T) {
	w := begin(t)
	_, one := w.token(all)
	_, other := w.token(all)
	_, text := w.ask(w.api, "POST", "/v1/actions", one, `{"way":"api","name":"review","repository":"a/fixed","number":5}`)
	var action struct {
		ID  string
		Job int64
	}
	if err := json.Unmarshal([]byte(text), &action); err != nil || action.Job == 0 {
		t.Fatal(text, err)
	}
	if status, again := w.ask(w.api, "GET", "/v1/actions/"+action.ID, one, ""); status != 200 || again != text {
		t.Error(status, again)
	}
	for _, id := range []string{action.ID, "0123", "x"} {
		if status, text := w.ask(w.api, "GET", "/v1/actions/"+id, other, ""); status != 404 {
			t.Error(status, text)
		}
	}
}

func TestBudgetThatIsUsedUp(t *testing.T) {
	w := begin(t)
	_, secret := w.token(`"api":"write","mcp":"none","everywhere":true,"budget":"1"`)
	const review = `"name":"review","repository":"a/fixed","number":5`
	if _, state, answer := w.act(secret, review); state != "done" {
		t.Fatal(answer)
	}
	job, err := w.store.Claim(t.Context(), w.now, time.Hour)
	if err != nil || job == nil || job.Payer == "" {
		t.Fatal(job, err)
	}
	if err := w.store.Spend(t.Context(), job.Lease, store.Used{Model: "m"}, store.Dollar, w.now); err != nil {
		t.Fatal(err)
	}
	w.pull.Head = "def"
	if _, state, answer := w.act(secret, review); state != "refused" || !strings.Contains(answer, "used up") {
		t.Error(state, answer)
	}
}

func TestStart(t *testing.T) {
	w := begin(t)
	add := func(more func(*store.Order)) int64 {
		order := store.Order{Repository: w.known("a/fixed").ID, Number: 5, Head: w.pull.Head, Ready: w.now.Add(time.Hour)}
		more(&order)
		id, _, err := w.store.Add(t.Context(), order, w.now)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	job := add(func(*store.Order) {})
	_, blind := w.token(`"api":"write","mcp":"none","repositories":["a/on"],"budget":"5"`)
	body, _ := json.Marshal(job)
	if _, state, answer := w.act(blind, `"name":"start","number":`+string(body)); state != "refused" || answer != string(missing) {
		t.Error(state, answer)
	}
	w.pull.Head = "new"
	if status, text := w.order(`"name":"start","number":` + string(body)); status != 403 || !strings.Contains(text, "another commit") {
		t.Error(status, text)
	}
	w.pull.Head = "abc"
	if status, text := w.order(`"name":"start","number":` + string(body)); status != 200 {
		t.Error(status, text)
	}
	if latest, err := w.store.Latest(t.Context(), w.known("a/fixed").ID, 5); err != nil || !latest.Requested {
		t.Errorf("%+v %v", latest, err)
	}
	if status, _ := w.order(`"name":"start","number":` + string(body)); status != 404 {
		t.Error("starts twice", status)
	}
}

func TestPlatformWithProblems(t *testing.T) {
	w := begin(t)
	_, secret := w.token(all)
	const review = `"name":"review","repository":"a/fixed","number":5`
	for status, want := range map[int][2]string{404: {"refused", "GitHub refused: 404"}, 502: {"failed", "The log of the service says why."}, 429: {"failed", "did not work"}} {
		w.problem = &github.Error{Status: status, Text: "secret detail"}
		if _, state, answer := w.act(secret, review); state != want[0] || !strings.Contains(answer, want[1]) || strings.Contains(answer, "secret") {
			t.Error(status, state, answer)
		}
	}
	w.problem = errors.New("secret detail")
	if status, text := w.order(`"name":"search"`); status != 502 || strings.Contains(text, "secret") {
		t.Error(status, text)
	}
	w.problem = nil
	w.pull.RepositoryNumber = 42 // somebody else has taken over the name
	if _, state, answer := w.act(secret, review); state != "refused" || answer != string(missing) {
		t.Error(state, answer)
	}
}

func TestBodies(t *testing.T) {
	w := begin(t)
	for _, body := range []string{"", "[]", "{}{}", `{"person":1}`, `{"Nonsense":1}`, `{"name":"` + strings.Repeat("x", maxBody) + `"}`} {
		if status, _ := w.ask(w.web, "POST", "/v1/orders", "", body); status != 400 {
			t.Errorf("%.30q: %d", body, status)
		}
	}
	for _, rights := range []string{`"api":"write","mcp":"none","everywhere":true,"budget":"-1"`, `"api":"write","mcp":"none","everywhere":true`, `"api":"write","mcp":"none","budget":"1"`,
		`"api":"write","mcp":"none","everywhere":true,"repositories":["a/on"],"budget":"1"`, `"api":"write","mcp":"none","repositories":["a/nothing"],"budget":"1"`} {
		if status, text := w.ask(w.web, "POST", "/v1/tokens", "", `{"person":{"name":"admin"},"name":"x","days":9,`+rights+`}`); status != 400 {
			t.Error(rights, status, text)
		}
	}
}

func TestBrokerAsks(t *testing.T) {
	w := begin(t)
	server := httptest.NewServer(w.Broker())
	defer server.Close()
	for name, want := range map[string]string{"a/fixed": "full", "a/on": "none", "a/unknown": "none"} {
		answer, err := http.Get(server.URL + "/v1/access/" + name)
		if err != nil {
			t.Fatal(err)
		}
		text, _ := io.ReadAll(answer.Body)
		_ = answer.Body.Close()
		if strings.TrimSpace(string(text)) != `{"access":"`+want+`"}` {
			t.Error(name, string(text))
		}
	}
	_ = w.store.Close()
	if status, _ := w.ask(w.Broker(), "GET", "/v1/access/a/on", "", ""); status != 500 {
		t.Error("an answer although nobody knows", status)
	}
}

// A review that has begun and waits for a limit, with an estimate of 5 $, of which 1 $ is spent by the server.
func (w *world) begun(payer string) *store.Job {
	w.Helper()
	ctx := w.Context()
	if _, _, err := w.store.Add(ctx, store.Order{Repository: w.known("a/fixed").ID, Number: 5, Head: w.pull.Head, Payer: payer, Ready: w.now}, w.now); err != nil {
		w.Fatal(err)
	}
	job, err := w.store.Claim(ctx, w.now, time.Hour)
	if err != nil || job == nil {
		w.Fatal(job, err)
	}
	wide := store.Limit{Amount: 100 * store.Dollar}
	if _, err := w.store.Begin(ctx, job.Lease, 5*store.Dollar, store.Limits{FiveHours: wide, Week: wide, Month: wide, MonthStartsOn: 1}, w.now); err != nil {
		w.Fatal(err)
	}
	if err := errors.Join(w.store.Paid(ctx, job.Lease, "", store.Used{Model: "m"}, store.Dollar, store.Place{}, []byte("x"), w.now),
		w.store.Postpone(ctx, job.Lease, w.now.Add(time.Hour), store.LimitMark+"x")); err != nil {
		w.Fatal(err)
	}
	return job
}

// @relation(REV-100, scope=function)
func TestTakingOverAReviewThatHasBegun(t *testing.T) {
	const review = `"name":"review","repository":"a/fixed","number":5`
	w := begin(t)
	w.begun("")
	_, poor := w.token(`"api":"write","mcp":"none","everywhere":true,"budget":"3.99"`)
	if _, state, answer := w.act(poor, review); state != "refused" || !strings.Contains(answer, "rest of this review will cost about 4.00 $") {
		t.Error(state, answer)
	}
	_, rich := w.token(`"api":"write","mcp":"none","everywhere":true,"budget":"4"`)
	if _, state, answer := w.act(rich, review); state != "done" {
		t.Error(state, answer)
	}
	// It only pays for what comes from now on.
	if _, text := w.ask(w.api, "GET", "/v1/status?way=api", rich, ""); !strings.Contains(text, `"used_dollars_this_month":0}`) {
		t.Error(text)
	}
	// The rest is reserved, so nothing else fits into the budget.
	w.pull.Number, w.pull.Head = 6, "def"
	if _, state, answer := w.act(rich, `"name":"review","repository":"a/fixed","number":6`); state != "refused" || !strings.Contains(answer, "used up") {
		t.Error(state, answer)
	}
}

func TestSpendingStaysWithItsPayer(t *testing.T) {
	w := begin(t)
	id, secret := w.token(all)
	w.begun(id)
	spent := func() {
		t.Helper()
		if _, text := w.ask(w.api, "GET", "/v1/status?way=api", secret, ""); !strings.Contains(text, `"used_dollars_this_month":1}`) {
			t.Error(text)
		}
	}
	spent()
	if status, text := w.order(`"name":"review","repository":"a/fixed","number":5`); status != 200 { // a person takes it over
		t.Fatal(status, text)
	}
	spent()
}

func TestPersonLearnsWhatThePlatformRefuses(t *testing.T) {
	w := begin(t)
	w.problem = &github.Error{Status: 404, Text: "secret detail"}
	if status, text := w.order(`"name":"review","repository":"a/fixed","number":5`); status != 403 || text != `{"error":"GitHub refused: 404"}` {
		t.Error(status, text)
	}
}

func TestOrdersItsOwnReviewAgain(t *testing.T) {
	w := begin(t)
	id, secret := w.token(all) // 5 $, as much as the review needs
	w.begun(id)
	if _, state, answer := w.act(secret, `"name":"review","repository":"a/fixed","number":5`); state != "done" {
		t.Error(answer)
	}
}

// What is not known now must not end reviews, and strangers only appear by name.
//
// @relation(REV-085, REV-906, scope=function)
func TestUnclearAccountsStayAsTheyWere(t *testing.T) {
	w := begin(t)
	w.installed, w.unclear, w.others = []platform.Installed{{Number: 9, Name: "b/new"}}, []string{"A"}, []string{"evil"}
	if err := w.Search(t.Context()); err == nil || !strings.Contains(err.Error(), "about A,") {
		t.Error(err)
	}
	has := func(name string, want bool) {
		t.Helper()
		if one, err := w.store.Known(t.Context(), url, name); err != nil || one.Access != want {
			t.Error(name, one, err)
		}
	}
	has("a/on", true)
	has("b/new", true)
	if shown, err := w.allRepositories(t.Context()); err != nil || fmt.Sprint(shown.Others) != "[evil]" || !strings.Contains(shown.Error, "about A,") || shown.Searched == nil {
		t.Errorf("%+v %v", shown, err)
	}
	w.installed, w.unclear, w.others = []platform.Installed{}, []string{"b"}, nil
	_ = w.Search(t.Context())
	has("a/on", false)
	has("b/new", true)
	w.unclear = nil
	if err := w.Search(t.Context()); err != nil {
		t.Error(err)
	}
	has("b/new", false)
}

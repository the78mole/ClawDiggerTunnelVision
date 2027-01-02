package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/desk"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/rights"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/run"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
)

type object = map[string]any

// world is an API with the real desk of a coordinator behind it, and an invented platform.
type world struct {
	*testing.T
	store  *store.Store
	tokens rights.Tokens
	now    time.Time
	api    http.Handler
}

func (w *world) Repositories(context.Context) (platform.Listing, error) {
	return platform.Listing{Found: []platform.Installed{{Number: 1, Name: "a/b"}, {Number: 2, Name: "a/Secret"}, {Number: 3, Name: "c/new"}}}, nil
}

func (w *world) NewestCommit(context.Context, string, string) (string, error) { return "base", nil }

func (w *world) DefaultCommit(context.Context, string) (string, error) { return "newest", nil }

func (w *world) Number(_ context.Context, name string) (int64, error) {
	return map[string]int64{"a/b": 1, "a/Secret": 2, "c/new": 3}[name], nil
}

func (w *world) Pull(context.Context, string, int) (platform.Pull, error) {
	return platform.Pull{Number: 5, RepositoryNumber: 1, Head: "abcdef0123456789", Open: true, Title: "T"}, nil
}

func must[T any](found T, err error) T {
	if err != nil {
		panic(err)
	}
	return found
}

func begin(t *testing.T) *world {
	t.Helper()
	w := &world{T: t, now: time.Now().Truncate(time.Second)}
	folder := t.TempDir()
	if err := os.MkdirAll(filepath.Join(folder, "api"), 0o700); err != nil {
		t.Fatal(err)
	}
	settings, err := config.Parse("github: {app_id: 1, private_key_file: /k}\nrepositories: [a/b, a/Secret]\npublish: [a/b]\napi: {names: [api.lan]}\ndesk: " + folder +
		"\nweb: {address: 'https://digger.lan', sign_in: {password: {name: mole, hash: 'v1:aaaaaaaaaaaaaaaaaaaaaa==:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb='}}}\n")
	if err != nil {
		t.Fatal(err)
	}
	w.store = must(store.Open(t.Context(), filepath.Join(folder, "x.db")))
	t.Cleanup(func() { _ = w.store.Close() })
	now := func() time.Time { return w.now }
	behind := desk.New(settings, w, w, w.store, now)
	if err := behind.Search(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.tokens = rights.NewTokens(settings, w.store, now)
	listener := must(run.ListenPrivate(filepath.Join(folder, "api/desk.sock")))
	t.Cleanup(func() { _ = listener.Close() })
	go func() { _ = http.Serve(listener, behind.API()) }() //nolint:gosec // ends with the test
	w.api = must(New(settings, folder, now))
	return w
}

func (w *world) token(given store.Rights) string {
	w.Helper()
	_, secret, err := w.tokens.Create(w.Context(), rights.Creator{Name: "mole"}, "robot", given, 9)
	if err != nil {
		w.Fatal(err)
	}
	return secret
}

func (w *world) send(secret, method, path, body string, change func(*http.Request)) (int, string, http.Header) {
	w.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Host = "api.lan:8082"
	if secret != "" {
		request.Header.Set("Authorization", "Bearer "+secret)
	}
	if change != nil {
		change(request)
	}
	recorder := httptest.NewRecorder()
	w.api.ServeHTTP(recorder, request)
	return recorder.Code, strings.TrimSpace(recorder.Body.String()), recorder.Header()
}

func (w *world) get(secret, path string, into any) {
	w.Helper()
	status, text, _ := w.send(secret, "GET", prefix+path, "", nil)
	if status != 200 || json.Unmarshal([]byte(text), into) != nil {
		w.Fatal(path, status, text)
	}
}

var all = store.Rights{API: "write", MCP: "write", Security: true, Everywhere: true, Budget: 5 * store.Dollar}

const review = `{"verdict":"open","findings":[{"kind":"defect","rule":"SEC-01","severity":"high","path":"a.py","line":7,"title":"SQL injection","text":"An attacker"},` +
	`{"kind":"defect","rule":"COR-01","severity":"low","path":"b.py","line":1,"title":"Harmless","text":"x"}],"fixed":[],"dropped":[{"finding":{"kind":"defect","rule":"SEC-02","severity":"high","path":"c","line":1,"title":"Secret drop","text":""},"reason":"no"}],` +
	`"reports":[{"tool":"bandit","files":1,"state":"ran","messages":[{"tool":"bandit","path":"a.py","line":2,"rule":"S1","text":"password"}]}],"parts":{"done":1,"total":2},"left_out":["large"]}`

// reviewed adds a finished review.
func (w *world) reviewed(repository int64, number int, isWritten bool) int64 {
	w.Helper()
	ctx, id := w.Context(), int64(0)
	var err error
	if number == 0 {
		id, err = w.store.Estimate(ctx, store.Order{Repository: repository, Head: "h", Title: "Whole"}, w.now)
	} else {
		id, _, err = w.store.Add(ctx, store.Order{Repository: repository, Number: number, Head: "h", Title: "T", Ready: w.now}, w.now)
	}
	if err != nil {
		w.Fatal(err)
	}
	job := must(w.store.Claim(ctx, w.now, time.Hour))
	if err := errors.Join(w.store.Spend(ctx, job.Lease, store.Used{Model: "m", Input: 10, Output: 3}, store.Dollar/2, w.now),
		w.store.KeepReview(ctx, job.Lease, store.Review{Data: []byte(review), Findings: 2, Lines: 7, Model: "m", Settings: []byte("{}")}, isWritten, w.now)); err != nil {
		w.Fatal(err)
	}
	if isWritten {
		if err := w.store.FinishPost(ctx, id, store.Posted{State: "done", Verdict: "x"}); err != nil {
			w.Fatal(err)
		}
	}
	return id
}

// @relation(REV-095, REV-130, REV-131, scope=function)
func TestWhoGetsIn(t *testing.T) {
	w := begin(t)
	secret := w.token(all)
	for name, one := range map[string]struct {
		secret string
		change func(*http.Request)
		status int
	}{
		"right": {secret, nil, 200}, "none": {"", nil, 401}, "other": {strings.Replace(secret, secret[len(secret)-4:], "xxxx", 1), nil, 401}, "basic": {"", func(r *http.Request) { r.SetBasicAuth("x", secret) }, 401},
		"lower case": {"", func(r *http.Request) { r.Header.Set("Authorization", "bearer  "+secret) }, 200}, "other name": {secret, func(r *http.Request) { r.Host = "evil.example" }, 403},
		"address": {secret, func(r *http.Request) { r.Host = "192.168.1.5:8082" }, 200}, "own origin": {secret, func(r *http.Request) { r.Header.Set("Origin", "http://api.lan:8082") }, 200},
		"other origin": {secret, func(r *http.Request) { r.Header.Set("Origin", "http://evil.example") }, 403}, "null": {secret, func(r *http.Request) { r.Header.Set("Origin", "null") }, 403},
		"empty origin": {secret, func(r *http.Request) { r.Header.Set("Origin", "") }, 403}, "two origins": {secret, func(r *http.Request) { r.Header["Origin"] = []string{"http://api.lan:8082", "http://evil.example"} }, 403},
	} {
		status, text, head := w.send(one.secret, "GET", prefix+"/status", "", one.change)
		if status != one.status || (status == 401) != (head.Get("WWW-Authenticate") == "Bearer") || strings.Contains(text, secret) {
			t.Error(name, status, text)
		}
	}
	for path, want := range map[string]int{description: 200, docs: 401, "/.well-known/oauth-protected-resource": 404, prefix + "/nothing": 401, "/": 401} { // without Swagger UI, there is no page
		if status, text, _ := w.send("", "GET", path, "", nil); status != want {
			t.Error(path, status, text)
		}
	}
	if status, _, _ := w.send(secret, "GET", prefix+"/nothing", "", nil); status != 404 {
		t.Error(status)
	}
	onlyMCP := w.token(store.Rights{API: "none", MCP: "read", Everywhere: true})
	if status, text, _ := w.send(onlyMCP, "GET", prefix+"/status", "", nil); status != 403 || !strings.Contains(text, "not for the API") {
		t.Error(status, text)
	}
	onlyAPI := w.token(store.Rights{API: "read", MCP: "none", Everywhere: true})
	if status, text, _ := w.send(onlyAPI, "POST", "/mcp", "{}", nil); status != 403 || !strings.Contains(text, "not for the MCP server") {
		t.Error(status, text)
	}
	// Each token has its own minute.
	for range perMinute {
		w.send(onlyAPI, "GET", prefix+"/status", "", nil)
	}
	if status, _, head := w.send(onlyAPI, "GET", prefix+"/status", "", nil); status != 429 || head.Get("Retry-After") != "60" {
		t.Error(status, head)
	}
	if status, _, _ := w.send(onlyMCP, "POST", "/mcp", "{}", nil); status == 429 {
		t.Error("one token stops another")
	}
	w.now = w.now.Add(time.Minute)
	if status, _, _ := w.send(onlyAPI, "GET", prefix+"/status", "", nil); status != 200 {
		t.Error(status)
	}
	w.now = w.now.Add(9 * 24 * time.Hour)
	if status, _, _ := w.send(secret, "GET", prefix+"/status", "", nil); status != 401 {
		t.Error("an old token holds", status)
	}
}

// @relation(REV-096, scope=function)
func TestWhatATokenSees(t *testing.T) {
	w := begin(t)
	pull, unwritten, whole, other := w.reviewed(1, 5, true), w.reviewed(1, 6, false), w.reviewed(1, 0, true), w.reviewed(2, 5, true)
	if _, _, err := w.store.Add(t.Context(), store.Order{Repository: 2, Number: 9, Head: "x", Title: "Hidden", Ready: w.now}, w.now); err != nil {
		t.Fatal(err)
	}
	everything, few := w.token(all), w.token(store.Rights{API: "read", MCP: "none", Repositories: []int64{1}})
	var status struct {
		Queue  []object
		Limits []object
		Token  object `json:"access_token"`
	}
	if w.get(everything, "/status", &status); len(status.Queue) != 1 || len(status.Limits) != 3 || status.Token["budget_dollars_per_month"] != 5.0 {
		t.Errorf("%+v", status)
	}
	if w.get(few, "/status", &status); len(status.Queue) != 0 {
		t.Errorf("%+v", status)
	}
	var repositories []object
	if w.get(everything, "/repositories", &repositories); len(repositories) != 3 {
		t.Error(repositories)
	}
	if w.get(few, "/repositories", &repositories); len(repositories) != 1 || repositories[0]["name"] != "a/b" || repositories[0]["dollars"] != 1.5 || repositories[0]["reviews"] != 3.0 {
		t.Error(repositories)
	}
	for id, want := range map[int64]int{pull: 200, unwritten: 200, whole: 200, other: 404, 99: 404} {
		if status, text, _ := w.send(few, "GET", fmt.Sprintf("%s/reviews/%d", prefix, id), "", nil); status != want || want == 404 && strings.Contains(text, "a/Secret") {
			t.Error(id, status, text)
		}
	}
	type details struct {
		Findings, Dropped []object
		Hidden            bool `json:"confidential_left_out"`
		Analysers         []struct{ Messages []object }
		WebPage           string `json:"web_page"`
		Parts             object
	}
	for name, one := range map[string]struct {
		secret   string
		id       int64
		findings int
		hidden   bool
	}{"all": {everything, whole, 2, false}, "written": {few, pull, 2, true}, "not written": {few, unwritten, 1, true}, "whole": {few, whole, 1, true}} {
		var found details
		w.get(one.secret, fmt.Sprintf("/reviews/%d", one.id), &found)
		if len(found.Findings) != one.findings || found.Hidden != one.hidden || (len(found.Dropped) == 1) != (name == "all") || (found.Analysers[0].Messages == nil) != (name != "all") ||
			found.WebPage != fmt.Sprintf("https://digger.lan/jobs/%d", one.id) || (found.Parts != nil) != (one.id == whole) {
			t.Errorf("%s: %+v", name, found)
		}
	}
	var list struct {
		Reviews []object
		Next    *int64 `json:"next_before"`
	}
	if w.get(few, "/reviews?limit=2", &list); len(list.Reviews) != 2 || list.Next == nil || *list.Next != unwritten || list.Reviews[0]["findings"] != nil || list.Reviews[0]["pull_request"] != nil || list.Reviews[1]["findings"] != nil {
		t.Errorf("%+v", list)
	}
	list.Next = nil
	if w.get(few, fmt.Sprintf("/reviews?before=%d", unwritten), &list); len(list.Reviews) != 1 || list.Next != nil || list.Reviews[0]["findings"] != 2.0 {
		t.Errorf("%+v", list)
	}
	if w.get(everything, "/reviews?repository=A/B&pull_request=5", &list); len(list.Reviews) != 1 {
		t.Errorf("%+v", list)
	}
	for path, want := range map[string]int{"/reviews?repository=a/Secret": 404, "/reviews?limit=0": 422, "/reviews?limit=101": 422, "/reviews?before=x": 422, "/reviews?pull_request=-1": 422, "/usage?days=367": 422,
		"/reviews/x": 404, "/actions/x": 404} {
		if status, text, _ := w.send(few, "GET", prefix+path, "", nil); status != want {
			t.Error(path, status, text)
		}
	}
	var usage struct {
		Days, Models []object
		Dollars      float64
	}
	if w.get(few, "/usage?days=5", &usage); usage.Dollars != 1.5 || len(usage.Days) != 1 || len(usage.Models) != 1 || usage.Models[0]["calls"] != 3.0 || usage.Models[0]["input_tokens"] != 30.0 {
		t.Errorf("%+v", usage)
	}
}

// @relation(REV-099, REV-132, scope=function)
func TestChanges(t *testing.T) {
	w := begin(t)
	secret, reads := w.token(all), w.token(store.Rights{API: "read", MCP: "read", Everywhere: true})
	do := func(secret, method, path, body string, status int, answer string) {
		t.Helper()
		got, text, _ := w.send(secret, method, prefix+path, body, nil)
		if got != status || !strings.Contains(text, answer) {
			t.Errorf("%s %s %s: %d %s", method, path, body, got, text)
		}
	}
	do(reads, "PUT", "/repositories/a/b/pause", "", 403, "may only read")
	do(secret, "PUT", "/repositories/a/b/pause", "", 200, `"state":"done"`)
	do(secret, "POST", "/repositories/a/b/pulls/5/reviews", "{}", 409, "paused")
	do(secret, "DELETE", "/repositories/a/b/pause", "", 200, "not paused")
	do(secret, "PUT", "/repositories/c/new/activation", `{"write_on_github": false}`, 200, "is active")
	if known := must(w.store.Known(t.Context(), "https://github.com", "c/new")); known.Choice != store.Quiet {
		t.Error(known)
	}
	do(secret, "DELETE", "/repositories/c/new/activation", "", 200, "not active")
	do(secret, "DELETE", "/repositories/x/y/activation", "", 404, "does not exist")
	do(secret, "POST", "/repositories/search", "", 200, "up to date")
	do(secret, "POST", "/repositories/a/b/pulls/5/reviews", `{"deep": true}`, 200, `"review_id":1`)
	for _, body := range []string{"[]", "{", `{"deep": "x"}`, `{"depth": true}`, `{"at_once": true}`, `{} {}`, "null x"} {
		do(secret, "POST", "/repositories/a/b/pulls/5/reviews", body, 422, "detail")
	}
	do(secret, "POST", "/repositories/a/b/pulls/x/reviews", "{}", 422, "no number")
	do(secret, "POST", "/reviews/1/start", strings.Repeat(" ", maxBody+1), 413, "more than 100000 bytes")
	do(w.token(store.Rights{API: "write", MCP: "none", Everywhere: true}), "POST", "/repositories/a/b/pulls/5/reviews", "", 403, "no budget")
	do(secret, "GET", "/repositories/a/b/pause", "", 404, "nothing at this address")
	// A whole repository: a worker makes the estimate while the answer waits.
	go func() {
		for range 200 {
			time.Sleep(20 * time.Millisecond)
			if held, err := w.store.Claim(context.Background(), w.now, time.Hour); err == nil && held != nil && held.Number == 0 {
				_ = w.store.Offer(context.Background(), held.Lease, "claude-sonnet-5-6", []store.Part{{Lines: 1, Files: []string{"a"}, Estimate: 3 * store.Dollar}}, nil)
				return
			} else if held != nil {
				_ = w.store.Finish(context.Background(), held.Lease, "skipped", "x")
			}
		}
	}()
	do(secret, "POST", "/repositories/a/b/full-reviews", "{}", 200, "probably cost 3.00 $, or 1.50 $")
	do(secret, "POST", "/reviews/2/start", "{}", 409, "max_dollars")
	do(secret, "POST", "/reviews/2/start", `{"max_dollars": 1.5, "batch": true, "start_at": "`+w.now.Add(time.Hour).Format(time.RFC3339)+`", "finish_by": "`+w.now.Add(5*time.Hour).Format(time.RFC3339)+`"}`, 200, "ordered")
	do(secret, "POST", "/reviews/2/stop", `{"at_once": true}`, 200, "stopped")
	_, text, _ := w.send(secret, "PUT", prefix+"/repositories/a/b/pause", "", nil)
	id := regexp.MustCompile(`"id":"([0-9a-f]+)"`).FindStringSubmatch(text)[1]
	do(secret, "GET", "/actions/"+id, "", 200, `"review_id":null`)
	do(reads, "GET", "/actions/"+id, "", 404, "")
}

func rpc(method, params string) string {
	return `{"jsonrpc":"2.0","id":1,"method":"` + method + `","params":` + params + `}`
}

func TestHandshakeOfEarlierVersions(t *testing.T) {
	w := begin(t)
	secret := w.token(all)
	for _, one := range []struct {
		body, header string
		status       int
		answer       string
	}{
		{rpc("initialize", `{"protocolVersion":"2025-06-18","capabilities":{}}`), "", 200, `"protocolVersion":"2025-06-18"`}, {rpc("initialize", `{"protocolVersion":"1999-01-01"}`), "", 200, `"protocolVersion":"2025-11-25"`},
		{`{"jsonrpc":"2.0","method":"notifications/initialized"}`, "2025-06-18", 202, ""}, {rpc("ping", `{}`), "2025-06-18", 200, `"result":{}`}, {rpc("tools/list", `{}`), "2025-11-25", 200, `"name":"get_status"`},
		{rpc("tools/list", `{}`), "", 200, `"name":"get_status"`}, {rpc("tools/list", `{}`), "2024-01-01", 400, "-32022"}, {rpc("nothing", `{}`), "2025-06-18", 200, "-32601"}, {"{", "", 400, "-32700"}, {"[]", "", 400, "-32600"},
		{`{"jsonrpc":"2.0","id":null,"method":"ping"}`, "", 400, "-32600"}, {`{"jsonrpc":"1.0","id":1,"method":"ping"}`, "", 400, "-32600"}, {rpc("tools/call", `{"name":"nothing"}`), "", 400, "-32602"}, {rpc("tools/call", `[]`), "", 400, "-32602"},
	} {
		status, text, _ := w.send(secret, "POST", "/mcp", one.body, func(r *http.Request) {
			if one.header != "" {
				r.Header.Set("Mcp-Protocol-Version", one.header)
			}
		})
		if status != one.status || !strings.Contains(text, one.answer) || status == 202 && text != "" || strings.Contains(text, "resultType") {
			t.Errorf("%s %q: %d %s", one.body, one.header, status, text)
		}
	}
	if status, _, head := w.send(secret, "GET", "/mcp", "", nil); status != 405 || head.Get("Allow") != "POST" {
		t.Error(status)
	}
}

// https://modelcontextprotocol.io/specification/2026-07-28/basic/transports/streamable-http, "Server Validation"
func TestVersionWithoutAHandshake(t *testing.T) {
	w := begin(t)
	secret := w.token(all)
	meta := `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`
	heads := func(version, method, name string) func(*http.Request) {
		return func(r *http.Request) {
			r.Header.Set("Mcp-Protocol-Version", version)
			r.Header.Set("Mcp-Method", method)
			if name != "" {
				r.Header.Set("Mcp-Name", name)
			}
		}
	}
	for name, one := range map[string]struct {
		body   string
		change func(*http.Request)
		status int
		answer string
	}{
		"discover": {rpc("server/discover", "{"+meta+"}"), heads(modern, "server/discover", ""), 200, `"supportedVersions":["2026-07-28","2025-11-25"`},
		"list":     {rpc("tools/list", "{"+meta+"}"), heads(modern, "tools/list", ""), 200, `"ttlMs":300000`}, "call": {rpc("tools/call", `{"name":"get_status",`+meta+"}"), heads(modern, "tools/call", "get_status"), 200, `"resultType":"complete"`},
		"encoded name": {rpc("tools/call", `{"name":"get_status",`+meta+"}"), heads(modern, "tools/call", "=?base64?Z2V0X3N0YXR1cw==?="), 200, `"isError":false`},
		"other name":   {rpc("tools/call", `{"name":"get_status",`+meta+"}"), heads(modern, "tools/call", "get_usage"), 400, "-32020"}, "no name": {rpc("tools/call", `{"name":"get_status",`+meta+"}"), heads(modern, "tools/call", ""), 400, "-32020"},
		"other method": {rpc("tools/list", "{"+meta+"}"), heads(modern, "tools/call", ""), 400, "-32020"}, "other version": {rpc("tools/list", "{"+meta+"}"), heads("2025-11-25", "tools/list", ""), 400, "-32020"},
		"future": {rpc("tools/list", strings.ReplaceAll("{"+meta+"}", modern, "2030-01-01")), heads("2030-01-01", "tools/list", ""), 400, "-32022"}, "no meta": {rpc("tools/list", "{}"), heads(modern, "tools/list", ""), 400, "-32602"},
		"no capabilities": {rpc("tools/list", `{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}`), heads(modern, "tools/list", ""), 400, "-32602"},
		"unknown":         {rpc("nothing", "{"+meta+"}"), heads(modern, "nothing", ""), 404, "-32601"}, "handshake": {rpc("initialize", "{"+meta+"}"), heads(modern, "initialize", ""), 404, "-32601"},
	} {
		if status, text, _ := w.send(secret, "POST", "/mcp", one.body, one.change); status != one.status || !strings.Contains(text, one.answer) {
			t.Errorf("%s: %d %s", name, status, text)
		}
	}
}

func TestTools(t *testing.T) {
	w := begin(t)
	id := w.reviewed(1, 5, true)
	secret, reads := w.token(all), w.token(store.Rights{API: "none", MCP: "read", Repositories: []int64{1}})
	call := func(secret, name, arguments string) (isError bool, text string) {
		t.Helper()
		status, answer, _ := w.send(secret, "POST", "/mcp", rpc("tools/call", `{"name":"`+name+`","arguments":`+arguments+`}`), nil)
		var found struct {
			Result struct {
				Content []struct{ Text string }
				IsError bool
				Data    json.RawMessage `json:"structuredContent"`
			}
		}
		if status != 200 || json.Unmarshal([]byte(answer), &found) != nil || len(found.Result.Content) != 1 || found.Result.IsError == (found.Result.Data != nil) {
			t.Fatal(name, status, answer)
		}
		return found.Result.IsError, found.Result.Content[0].Text
	}
	for _, one := range []struct{ secret, name, arguments, answer string }{
		{secret, "get_status", `{}`, `{"note":"` + note + `","data":{`}, {secret, "list_repositories", `{}`, `"name":"c/new"`}, {secret, "list_reviews", `{"repository":"a/b","pull_request":5,"before":null,"limit":1}`, `"verdict":"open"`},
		{secret, "get_review", fmt.Sprintf(`{"review_id":%d}`, id), "SQL injection"}, {reads, "get_review", fmt.Sprintf(`{"review_id":%d}`, id), `"confidential_left_out":true`}, {secret, "get_usage", `{"days":3}`, `"dollars":0.5`},
		{secret, "pause_repository", `{"repository":"a/b"}`, "is paused"}, {secret, "resume_repository", `{"repository":"a/b"}`, "not paused"}, {secret, "review_pull_request", `{"repository":"a/b","pull_request":5,"deep":false}`, "is ordered"},
	} {
		if failed, text := call(one.secret, one.name, one.arguments); failed || !strings.Contains(text, one.answer) {
			t.Errorf("%s %s: %s", one.name, one.arguments, text)
		}
	}
	for _, one := range []struct{ secret, name, arguments, answer string }{
		{reads, "pause_repository", `{"repository":"a/b"}`, "may only read"}, {reads, "list_reviews", `{"repository":"a/Secret"}`, "does not exist"}, {secret, "get_review", `{}`, "review_id is missing"}, {secret, "get_review", `{"review_id":0}`, "not possible"},
		{secret, "get_review", `{"review_id":99}`, "does not exist"}, {secret, "get_review", `{"review_id":"1"}`, ""}, {secret, "list_reviews", `{"limit":101}`, "limit is not possible"}, {secret, "get_usage", `{"days":0}`, "days is not possible"},
		{secret, "get_status", `{"x":1}`, "no argument"}, {secret, "stop_full_review", fmt.Sprintf(`{"review_id":%d}`, id), "does not exist"}, {secret, "start_full_review", `{"review_id":1}`, "max_dollars is missing"},
		{secret, "start_full_review", `{"review_id":1,"max_dollars":5,"start_at":"tomorrow"}`, "no time with a time zone"}, {secret, "get_action", `{"action_id":"../status"}`, "does not exist"},
	} {
		if failed, text := call(one.secret, one.name, one.arguments); !failed || !strings.Contains(text, one.answer) {
			t.Errorf("%s %s: %s", one.name, one.arguments, text)
		}
	}
}

// @relation(REV-097, scope=function)
func TestPageForTryingItOut(t *testing.T) {
	folder := t.TempDir()
	for _, name := range []string{"swagger-ui.css", "swagger-ui-bundle.js"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	settings := must(config.Parse("github: {app_id: 1, private_key_file: /k}\nrepositories: [a/b]\ndesk: " + folder + "\n"))
	w := &world{T: t, api: must(New(settings, folder, time.Now))}
	for path, kind := range map[string]string{docs: "text/html; charset=utf-8", docs + "/swagger-ui.css": "text/css", docs + "/swagger-ui-bundle.js": "text/javascript", docs + "/swagger.js": "text/javascript", description: "application/json"} {
		if status, _, head := w.send("", "GET", path, "", func(r *http.Request) { r.Host = "localhost" }); status != 200 || head.Get("Content-Type") != kind || !strings.Contains(head.Get("Content-Security-Policy"), "default-src 'none'") {
			t.Error(path, status, head)
		}
	}
	if status, text, _ := w.send("clawdigger_0123456789abcdef_"+strings.Repeat("a", 43), "GET", prefix+"/status", "", func(r *http.Request) { r.Host = "localhost" }); status != 503 || !strings.Contains(text, "does not answer") {
		t.Error("without a coordinator", status, text)
	}
}

// The description names exactly what this program answers.
func TestDescriptionFits(t *testing.T) {
	var found struct{ Paths map[string]map[string]any }
	if err := json.Unmarshal(must(files.ReadFile("files/openapi.json")), &found); err != nil {
		t.Fatal(err)
	}
	w := begin(t)
	secret := w.token(all)
	for path, methods := range found.Paths {
		for method := range methods {
			address := strings.NewReplacer("{owner}", "a", "{name}", "b", "{number}", "5", "{id}", "77").Replace(path)
			if status, text, _ := w.send(secret, strings.ToUpper(method), address, "", nil); status == 405 || status == 404 && strings.Contains(text, "nothing at this address") {
				t.Error(method, path, status, text)
			}
		}
	}
}

package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/desk"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/life"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/run"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/view"
)

const password = "correct horse battery"

// world is a web page with the real desk of a coordinator behind it, and an invented platform.
type world struct {
	*testing.T
	store   *store.Store
	now     time.Time
	page    http.Handler
	cookie  string
	problem error // of the search
	others  []string
	down    error // for everything else
	hub     *httptest.Server
	project *outside
	account string // answer about the one who signs in
	asked   []string
}

func (w *world) Repositories(context.Context) (platform.Listing, error) {
	return platform.Listing{Found: []platform.Installed{{Number: 1, Name: "a/b", Branch: "main"}, {Number: 2, Name: "c/d", Branch: "dev"}, {Number: 3, Name: "c/new", Branch: "main"}}, Others: w.others}, w.problem
}

func (w *world) NewestCommit(context.Context, string, string) (string, error) { return "base", nil }

func (w *world) DefaultCommit(context.Context, string) (string, error) { return "newest", w.down }

func (w *world) Number(_ context.Context, name string) (int64, error) {
	return map[string]int64{"a/b": 1, "c/d": 2, "c/new": 3}[name], nil
}

func (w *world) Pull(context.Context, string, int) (platform.Pull, error) {
	return platform.Pull{Number: 5, RepositoryNumber: 1, Head: "abc", Open: true, Title: "T"}, nil
}

func must[T any](found T, err error) T {
	if err != nil {
		panic(err)
	}
	return found
}

func begin(t *testing.T, more string, repositories ...string) *world {
	t.Helper()
	w := &world{T: t, now: time.Date(2027, 1, 20, 12, 0, 0, 0, time.Local), account: `{"id": 7, "login": "mole"}`}
	folder := t.TempDir()
	if err := errors.Join(os.MkdirAll(filepath.Join(folder, "desk/web"), 0o700), os.WriteFile(filepath.Join(folder, "secret"), []byte("s3cret\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	w.hub = httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.asked = append(w.asked, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")+" "+string(body))
		if r.URL.Path == "/login/oauth/access_token" {
			_, _ = io.WriteString(out, `{"access_token": "t0ken"}`)
		} else {
			_, _ = io.WriteString(out, w.account)
		}
	}))
	t.Cleanup(w.hub.Close)
	if more == "" {
		more = "web: {names: [digger.lan], address: 'https://digger.lan', sign_in: {password: {name: admin, hash: '" + must(HashOf(password)) + "'}, github: {client_id: Iv1.x, client_secret_file: " +
			filepath.Join(folder, "secret") + ", accounts: [mole]}}}\n"
	}
	settings, err := config.Parse("github: {app_id: 1, private_key_file: /k}\nrepositories: [" + strings.Join(append([]string{"a/b"}, repositories...), ", ") + "]\npublish: [a/b]\nlimits: {five_hours: 6, week: 23, month: 100, hard: [week]}\ndesk: " +
		folder + "/desk\nnew_thing: 1\n" + more)
	if err != nil {
		t.Fatal(err)
	}
	w.store = must(store.Open(t.Context(), filepath.Join(folder, "x.db")))
	t.Cleanup(func() { _ = w.store.Close() })
	behind := desk.New(settings, w, w, w.store, func() time.Time { return w.now })
	if err := behind.Search(t.Context()); err != nil {
		t.Fatal(err)
	}
	listener := must(run.ListenPrivate(filepath.Join(folder, "desk/web/desk.sock")))
	t.Cleanup(func() { _ = listener.Close() })
	go func() { _ = http.Serve(listener, behind.Web()) }() //nolint:gosec // ends with the test
	settings.URL = w.hub.URL
	w.project = &outside{hub: w.hub.Client().Transport}
	w.page = must(New(settings, &http.Client{Transport: w.project}, func() time.Time { return w.now }))
	return w
}

type answer struct {
	status int
	head   http.Header
	text   string
}

func (w *world) send(method, path, form string, change func(*http.Request)) answer {
	w.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(form))
	request.Host = "127.0.0.1:8080"
	if w.cookie != "" {
		request.Header.Set("Cookie", w.cookie)
	}
	if method == "POST" {
		request.Header.Set("Origin", "http://127.0.0.1:8080")
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if change != nil {
		change(request)
	}
	recorder := httptest.NewRecorder()
	w.page.ServeHTTP(recorder, request)
	return answer{recorder.Code, recorder.Header(), recorder.Body.String()}
}

func (w *world) get(path string) string {
	w.Helper()
	got := w.send("GET", path, "", nil)
	if got.status != 200 {
		w.Fatalf("%s: %d %s", path, got.status, got.text)
	}
	return got.text
}

func (w *world) signIn() {
	w.Helper()
	got := w.send("POST", "/sign-in", url.Values{"name": {"admin"}, "password": {password}}.Encode(), nil)
	w.cookie, _, _ = strings.Cut(got.head.Get("Set-Cookie"), ";")
	if got.status != 303 || !strings.HasPrefix(w.cookie, sessionCookie+"=") {
		w.Fatal(got)
	}
}

func (w *world) has(text string, all ...string) {
	w.Helper()
	for _, one := range all {
		if !strings.Contains(text, one) {
			w.Errorf("no %q in\n%.6000s", one, text)
		}
	}
}

func (w *world) hasNot(text string, all ...string) {
	w.Helper()
	for _, one := range all {
		if strings.Contains(text, one) {
			w.Errorf("%q stands there", one)
		}
	}
}

// reviewed adds a finished review of a pull request.
func (w *world) reviewed(number int, data string) int64 {
	w.Helper()
	ctx := w.Context()
	id, _, err := w.store.Add(ctx, store.Order{Repository: 1, Number: number, Head: "0123456789abcdef", Title: "A <b>title</b>", Ready: w.now}, w.now)
	if err != nil {
		w.Fatal(err)
	}
	job := must(w.store.Claim(ctx, w.now, time.Hour))
	if err := errors.Join(w.store.Spend(ctx, job.Lease, store.Used{Model: "claude-sonnet-5-6", Input: 1200, Output: 34}, 3*store.Dollar/2, w.now),
		w.store.KeepReview(ctx, job.Lease, store.Review{Data: []byte(data), Findings: 1, Lines: 1234, Model: "claude-sonnet-5-6", Settings: []byte("{}"),
			Guide: `{"summary":"It <i>adds</i> ` + "`x`" + `.","parts":[{"title":"One","text":"Look","files":["a/<b>.py"]}]}`}, true, w.now)); err != nil {
		w.Fatal(err)
	}
	return id
}

const nasty = `{"verdict":"open","findings":[{"kind":"clean_code","rule":"CC-RED-01","severity":"none","path":"b.py","line":3,"title":"Twice","text":"t"},` +
	`{"kind":"defect","rule":"SEC-01","severity":"high","path":"a/<script>x #1.py","line":7,"title":"A <script>alert(1)</script> hole","text":"Use ` + "`a < b`" + ` & more","analyser":"ruff","origin":{"job":3}}],` +
	`"fixed":[{"finding":{"kind":"defect","rule":"COR-01","severity":"low","path":"c.py","line":0,"title":"Gone","text":""},"reason":"it is <u>gone</u>"}],` +
	`"dropped":[{"finding":{"kind":"defect","rule":"","severity":"low","path":"d.py","line":1,"title":"Wrong","text":""},"reason":"no"}],"usage":{"input":1,"output":34,"cache_read":1199,"calls":2},` +
	`"reports":[{"tool":"ruff","files":2,"state":"ran","messages":[{"tool":"ruff","path":"a.py","line":2,"rule":"F401","text":"<img src=x>"}]},{"tool":"bandit","files":1,"state":"not installed","messages":[]}],` +
	`"requirements":["REQ-1 <x>"],"criteria":[],"model":"m"}`

// @relation(REV-091, REV-124, scope=function)
func TestOnlyPeopleWithASession(t *testing.T) {
	w := begin(t, "")
	for _, path := range []string{"/", "/repositories", "/repositories/a/b", "/consumption", "/jobs/1", "/tokens", "/events", "/nothing"} {
		if got := w.send("GET", path, "", nil); got.status != 303 || got.head.Get("Location") != "/sign-in" {
			t.Error(path, got)
		}
	}
	for _, path := range []string{"/repositories", "/repositories/a/b", "/jobs/1", "/tokens", "/theme"} {
		if got := w.send("POST", path, "action=pause", nil); got.status != 303 || got.head.Get("Location") != "/sign-in" {
			t.Error(path, got)
		}
	}
	page := w.get("/sign-in")
	w.has(page, `name="password"`, `href="https://digger.lan/sign-in/github"`, "GitHub", "<title>Sign in - ClawDigger</title>")
	w.hasNot(page, "Version", "web.js", "Repositories")
	w.cookie = sessionCookie + "=" + random()
	if got := w.send("GET", "/", "", nil); got.status != 303 {
		t.Error("an invented session", got.status)
	}
	w.signIn()
	w.has(w.get("/"), "Signed in as admin", "Overview")
	if got := w.send("GET", "/sign-in", "", nil); got.status != 303 {
		t.Error(got.status)
	}
	before := w.cookie
	if got := w.send("POST", "/sign-out", "", nil); got.status != 303 {
		t.Error(got)
	}
	w.cookie = before
	if got := w.send("GET", "/", "", nil); got.status != 303 {
		t.Error("the session goes on")
	}
	w.signIn()
	w.now = w.now.Add(lifetime)
	if got := w.send("GET", "/", "", nil); got.status != 303 {
		t.Error("the session never ends")
	}
}

// @relation(REV-124, scope=function)
func TestWrongPasswords(t *testing.T) {
	w := begin(t, "")
	try := func(name, given string) answer {
		return w.send("POST", "/sign-in", url.Values{"name": {name}, "password": {given}}.Encode(), nil)
	}
	for i, one := range [][2]string{{"admin", "x"}, {"Admin", password}, {"", ""}, {"admin", password + " "}, {"admin", "y"}} {
		if got := try(one[0], one[1]); got.status != 403 || !strings.Contains(got.text, "The name or the password is wrong.") || got.head.Get("Set-Cookie") != "" {
			t.Error(i, got)
		}
	}
	if got := try("admin", password); got.status != 403 || !strings.Contains(got.text, "Wait 30 seconds") {
		t.Error("somebody can try as often as they like", got)
	}
	w.now = w.now.Add(wrongPause)
	w.signIn()
	if _, err := HashOf("short"); err == nil {
		t.Error("a short password")
	}
}

// @relation(REV-124, scope=function)
func TestSignInWithGitHub(t *testing.T) {
	w := begin(t, "")
	start := w.send("GET", startPath, "", nil)
	address := must(url.Parse(start.head.Get("Location")))
	question := address.Query()
	if start.status != 303 || question.Get("code_challenge_method") != "S256" || question.Get("redirect_uri") != "https://digger.lan/sign-in/github/callback" || question.Get("client_id") != "Iv1.x" ||
		!strings.Contains(start.head.Get("Set-Cookie"), "HttpOnly; Secure; SameSite=Lax") {
		t.Fatal(start)
	}
	started, _, _ := strings.Cut(start.head.Get("Set-Cookie"), ";")
	back := func(state, code, cookie string) answer {
		return w.send("GET", callbackPath+"?"+url.Values{"state": {state}, "code": {code}}.Encode(), "", func(r *http.Request) { r.Header.Set("Cookie", cookie) })
	}
	for name, got := range map[string]answer{"no cookie": back(question.Get("state"), "c", ""), "other state": back(random(), "c", started), "no state": back("", "c", started),
		"empty cookie": back("", "c", startedCookie+"=."), "no code": back(question.Get("state"), "", started)} {
		if got.status != 403 || got.head.Get("Set-Cookie") != "" {
			t.Error(name, got.status)
		}
	}
	if len(w.asked) != 0 {
		t.Error("GitHub is asked", w.asked)
	}
	got := back(question.Get("state"), "c0de", started)
	if got.status != 303 || !strings.Contains(got.head.Get("Set-Cookie"), sessionCookie) || !strings.Contains(w.asked[0], "client_secret=s3cret") || !strings.Contains(w.asked[1], "Bearer t0ken") {
		t.Error(got, w.asked)
	}
	w.cookie, _, _ = strings.Cut(got.head.Get("Set-Cookie"), ";")
	w.has(w.get("/"), "Signed in as mole")
	w.cookie = ""
	for _, other := range []string{`{"id": 8, "login": "mole"}`, `{"id": 9, "login": "<b>evil"}`, `{"login": "mole"}`, `[]`} { // somebody else can take over a name
		w.account = other
		if got := back(question.Get("state"), "c0de", started); got.status != 403 || got.head.Get("Set-Cookie") != "" || strings.Contains(got.text, "<b>evil") {
			t.Error(other, got.status, got.text)
		}
	}
}

// @relation(REV-050, scope=function)
func TestDoor(t *testing.T) {
	w := begin(t, "")
	w.signIn()
	for host, known := range map[string]bool{"127.0.0.1": true, "[::1]:8080": true, "localhost:8080": true, "digger.lan": true, "DIGGER.lan:443": true, "evil.example": false,
		"digger.lan.evil.example": false, "": false, "127.0.0.1.evil.example": false, "a@digger.lan": false} {
		if got := w.send("GET", "/", "", func(r *http.Request) { r.Host = host }); (got.status == 200) != known {
			t.Error(host, got.status)
		}
	}
	for origin, known := range map[string]bool{"http://127.0.0.1:8080": true, "https://127.0.0.1:8080": true, "": false, "null": false, "http://evil.example": false, "http://127.0.0.1:81": false} {
		if got := w.send("POST", "/theme", "theme=dark", func(r *http.Request) { r.Header.Set("Origin", origin) }); (got.status == 303) != known {
			t.Error(origin, got.status)
		}
	}
	for _, path := range []string{"/", "/web.css", "/sign-in", "/nothing"} {
		got := w.send("GET", path, "", nil)
		if !strings.HasPrefix(got.head.Get("Content-Security-Policy"), "default-src 'none'") || got.head.Get("X-Content-Type-Options") != "nosniff" {
			t.Error(path, got.head)
		}
	}
	if got := w.send("DELETE", "/", "", nil); got.status != 405 {
		t.Error(got.status)
	}
	if got := w.send("GET", "/nothing", "", nil); got.status != 404 || !strings.Contains(got.text, "This page does not exist.") {
		t.Error(got)
	}
}

// @relation(REV-040, REV-085, REV-101, scope=function)
func TestPages(t *testing.T) {
	w := begin(t, "")
	w.signIn()
	page := w.get("/")
	w.has(page, "The service has not asked GitHub yet. One thing needs a person.", "No reviews yet.", "new_thing", "hard limit", "soft limit", "At a hard limit")
	job := w.reviewed(5, nasty)
	if err := errors.Join(w.store.Sign(t.Context(), life.Poll, w.now), w.store.Activate(t.Context(), 2, store.Quiet), w.store.Pause(t.Context(), 2, w.now)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.store.Add(t.Context(), store.Order{Repository: 1, Number: 6, Head: "x", Title: "Next", Ready: w.now.Add(5 * time.Minute)}, w.now); err != nil {
		t.Fatal(err)
	}
	page = w.get("/")
	w.has(page, "Reviews are waiting. Two things need a person.", `<a href="/jobs/1">a/b#5</a> has blocking findings`, "1 high: A &lt;b&gt;title&lt;/b&gt;", "1.50 $", "6.00 $",
		"Waits for further pushes until 12:05.", `action="/jobs/2"`, `Paused: <a href="/repositories/c/d">c/d</a>`, "1,234", "(in 5h 0m)", `class="count"`)
	w.hasNot(page, "<b>title", "{}", "%!", "&lt;span")

	page = w.get(fmt.Sprintf("/jobs/%d", job))
	w.has(page, "A &lt;script&gt;alert(1)&lt;/script&gt; hole", "Use <code>a &lt; b</code> &amp; more", "/a/b/blob/0123456789abcdef/a/%3Cscript%3Ex%20%231.py#L7", "First reported by ruff.",
		"Stands since job 3.", "It &lt;i&gt;adds&lt;/i&gt; <code>x</code>.", "a/&lt;b&gt;.py", "1 of 1 findings", "&lt;img src=x&gt;", "REQ-1 &lt;x&gt;", "not installed", "it is &lt;u&gt;gone&lt;/u&gt;",
		"clean-code.md#dry", "1,200", "?show=high#findings", "Fixed since the last review", "Left out by the counter-check")
	w.hasNot(page, "<script>alert", "<img src=x", "<i>adds", "{}", "%!")
	if high := w.get("/jobs/1?show=high"); strings.Contains(high, "Twice") || !strings.Contains(high, "hole") {
		t.Error("the filter")
	}
	w.has(w.get("/jobs/1?show=nothing"), "Twice")
	w.has(w.get("/jobs/2"), "Waits for further pushes", "Start now", "Open on GitHub")
	for _, path := range []string{"/jobs/99", "/jobs/x", "/jobs/-1", "/repositories/a/nothing", "/repositories/a", "/tokens/x"} {
		if got := w.send("GET", path, "", nil); got.status != 404 {
			t.Error(path, got.status)
		}
	}
	page = w.get("/repositories")
	w.has(page, "1 repository is reviewed, 1 is paused", "Activate quietly", "c/new", "Writes into pull requests", "Results only on this page", "Last update of the list: 12:00.")
	page = w.get("/repositories/a/b")
	w.has(page, "automatic review", "claude-sonnet-5-6: 1 ×, 1.50 $", "The service looks for .clawdigger.yml in a moment.", `value="standard"`, "So far")
	w.hasNot(page, `value="deactivate"`) // it stands in the settings
	w.has(w.get("/repositories/c/new"), "The service does nothing here.", `value="quiet"`)
	w.has(w.get("/repositories/c/d"), `value="deactivate"`, `value="end"`, "nothing is written on GitHub")
	page = w.get("/consumption")
	w.has(page, "1.50 $ in 30 days, all of it for a/b", "Jan 20", "<svg class=\"plot\">", "1,200", "All numbers")
	w.has(w.get("/consumption?by=model"), `aria-current="true">By model`)
	for _, file := range []string{"/web.css", "/web.js", "/copy.js", "/logo.png"} {
		if len(w.get(file)) < 100 {
			t.Error(file)
		}
	}
}

// @relation(REV-092, scope=function)
func TestEventsTellOfChanges(t *testing.T) {
	w := begin(t, "")
	w.signIn()
	server := httptest.NewServer(w.page)
	defer server.Close()
	request := must(http.NewRequestWithContext(t.Context(), "GET", server.URL+"/events", nil))
	request.Header.Set("Cookie", w.cookie)
	stream := must(http.DefaultClient.Do(request))
	defer stream.Body.Close()
	message := make([]byte, 15)
	if _, err := io.ReadFull(stream.Body, message); err != nil || string(message) != "data: changed\n\n" || stream.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatal(string(message), err)
	}
	began := time.Now()
	if err := w.store.Sign(t.Context(), "x", w.now); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(stream.Body, message); err != nil || time.Since(began) > 5*time.Second {
		t.Error("nobody tells of the change", err)
	}
	w.send("POST", "/sign-out", "", nil)
	if rest, err := io.ReadAll(stream.Body); err != nil || len(rest) > 15 {
		t.Error("it goes on after the sign-out", len(rest), err)
	}
}

// @relation(REV-072, REV-085, scope=function)
func TestOrders(t *testing.T) {
	w := begin(t, "")
	w.signIn()
	post := func(path, form string, status int) string {
		t.Helper()
		got := w.send("POST", path, form, nil)
		if got.status != status {
			t.Errorf("%s %s: %d %s", path, form, got.status, got.text)
		}
		return got.text
	}
	known := func(name string) store.Known { return must(w.store.Known(t.Context(), "https://github.com", name)) }
	post("/repositories/c/d", "action=quiet", 303)
	if one := known("c/d"); !one.IsActive() || one.Choice != store.Quiet {
		t.Error(one)
	}
	post("/repositories/c/d", "action=activate", 403)
	post("/repositories/c/d", "action=pause", 303)
	if known("c/d").Paused.IsZero() {
		t.Error("no pause")
	}
	post("/repositories/c/d", "action=end", 303)
	post("/repositories/c/d", "action=deactivate", 303)
	post("/repositories/a/b", "action=deactivate", 403)
	post("/repositories/a/nothing", "action=pause", 404)
	for _, form := range []string{"", "action=", "action=dance", "action=pause&x=1", "action=pause&action=end", "action=start-1x", "action=later-1", "action=later-1&at=25:00", "action=start-1&by=x&batch=on"} {
		post("/repositories/a/b", form, 400)
	}
	post("/repositories", "action=search", 303)
	w.problem = errors.New("GitHub <b>sleeps")
	post("/repositories", "action=search", 303)
	w.has(w.get("/repositories"), "GitHub &lt;b&gt;sleeps")
	w.problem, w.others = nil, []string{"org", "<b>x"}
	post("/repositories", "action=search", 303)
	w.has(w.get("/repositories"), "also installed by: org, &lt;b&gt;x. Their")

	// A whole repository: the files are counted, and then somebody confirms the price.
	post("/repositories/a/b", "action=deep", 303)
	w.has(w.get("/repositories/a/b"), "The service counts the files.", `http-equiv="refresh" content="5"`)
	held := must(w.store.Claim(t.Context(), w.now, time.Hour))
	if err := w.store.Offer(t.Context(), held.Lease, "claude-opus-5-6", []store.Part{{Lines: 2000, Files: []string{"a"}, Estimate: 3 * store.Dollar}, {Lines: 5, Files: []string{"b"}, Estimate: store.Dollar}}, nil); err != nil {
		t.Fatal(err)
	}
	page := w.get("/repositories/a/b")
	w.has(page, "About 4.00 $", "or 2.00 $ with the Batch API", "2,005 lines in 2 parts, commit newest, Deep", fmt.Sprintf(`value="start-%d"`, held.Job), `name="most" value="4.00"`, `value="04:00"`)
	post("/repositories/a/b", fmt.Sprintf("action=start-%d&most=3.5&at=04:00&by=", held.Job), 403)
	post("/repositories/a/b", fmt.Sprintf("action=later-%d&most=4&at=04:00&by=&batch=on", held.Job), 303)
	row := must(w.store.Row(t.Context(), held.Job))
	if row.State != "waiting" || row.Ready.Local().Format("2006-01-02 15:04") != "2027-01-21 04:00" {
		t.Errorf("%+v", row)
	}
	w.has(w.get("/repositories/a/b"), "Starts at 2027-01-21 04:00, with the Batch API", fmt.Sprintf(`value="stop-%d"`, held.Job))
	post("/repositories/a/b", fmt.Sprintf("action=stop-%d", held.Job), 303)
	post("/jobs/77", "action=start", 404)
	post("/jobs/77", "action=x", 400)
	if _, _, err := w.store.Add(t.Context(), store.Order{Repository: 1, Number: 5, Head: "abc", Title: "T", Ready: w.now.Add(time.Hour)}, w.now); err != nil {
		t.Fatal(err)
	}
	queue := must(w.store.Queue(t.Context()))
	post(fmt.Sprintf("/jobs/%d", queue[len(queue)-1].ID), "action=start", 303)
}

// @relation(REV-095, REV-098, REV-102, scope=function)
func TestTokens(t *testing.T) {
	w := begin(t, "")
	w.signIn()
	w.has(w.get("/tokens"), "New access token", `value="a/b"`, "Your access tokens", "None.")
	form := url.Values{"action": {"create"}, "name": {"Robot <b>"}, "days": {"9"}, "api": {"write"}, "mcp": {"none"}, "budget": {"2.50"}, "repository": {"a/b"}}
	created := w.send("POST", "/tokens", form.Encode(), nil)
	secret := regexp.MustCompile(`clawdigger_[0-9a-f]{16}_[A-Za-z0-9_-]{43}`).FindString(created.text)
	if created.status != 200 || secret == "" || strings.Contains(created.text, "web.js") {
		t.Fatal(created)
	}
	w.has(created.text, "Robot &lt;b&gt;", "0.00\u00a0$ of 2.50\u00a0$ this month", "copy.js")
	page := w.get("/tokens")
	w.hasNot(page, secret)
	address := regexp.MustCompile(`/tokens/[0-9a-f]{16}`).FindString(page)
	w.has(w.get(address), `value="Robot &lt;b&gt;"`, `value="2.5"`, `name="repository" value="a/b" checked`, `<option value="write" selected>`)
	for name, change := range map[string]func(url.Values){
		"no name": func(v url.Values) { v.Set("name", " ") }, "long name": func(v url.Values) { v.Set("name", strings.Repeat("x", 61)) }, "no days": func(v url.Values) { v.Set("days", "0") },
		"many days": func(v url.Values) { v.Set("days", "367") }, "no access": func(v url.Values) { v.Set("api", "none") }, "other access": func(v url.Values) { v.Set("api", "root") },
		"negative": func(v url.Values) { v.Set("budget", "-1") }, "expensive": func(v url.Values) { v.Set("budget", "10001") }, "no repository": func(v url.Values) { v.Del("repository") },
		"unknown repository": func(v url.Values) { v.Set("repository", "x/y") }, "control character": func(v url.Values) { v.Set("name", "a\x1bb") },
	} {
		wrong := url.Values{}
		for key, values := range form {
			wrong[key] = append([]string{}, values...)
		}
		change(wrong)
		if got := w.send("POST", "/tokens", wrong.Encode(), nil); got.status != 400 || !strings.Contains(got.text, `role="alert"`) {
			t.Error(name, got.status)
		}
	}
	form.Set("action", "change")
	form.Set("name", "Other")
	form.Del("days")
	if got := w.send("POST", address, form.Encode(), nil); got.status != 303 {
		t.Error(got)
	}
	w.has(w.get("/tokens"), "Other")
	// Nobody else sees it.
	admin := w.cookie
	w.cookie = ""
	started := w.send("GET", startPath, "", nil)
	cookie, _, _ := strings.Cut(started.head.Get("Set-Cookie"), ";")
	back := w.send("GET", callbackPath+"?code=c&state="+must(url.Parse(started.head.Get("Location"))).Query().Get("state"), "", func(r *http.Request) { r.Header.Set("Cookie", cookie) })
	w.cookie, _, _ = strings.Cut(back.head.Get("Set-Cookie"), ";")
	w.hasNot(w.get("/tokens"), "Other")
	for _, action := range []string{"revoke", "change"} {
		form.Set("action", action)
		if got := w.send("POST", address, form.Encode(), nil); got.status != 404 {
			t.Error(action, got.status)
		}
	}
	w.cookie = admin
	form.Set("action", "revoke")
	if got := w.send("POST", address, form.Encode(), nil); got.status != 303 {
		t.Error(got)
	}
	w.hasNot(w.get("/tokens"), "Other")
}

// @relation(REV-952, scope=function)
func TestLanguageAndColours(t *testing.T) {
	w := begin(t, "")
	w.signIn()
	w.reviewed(5, nasty)
	german := func(r *http.Request) { r.Header.Set("Accept-Language", "de-DE,de;q=0.9,en;q=0.8") }
	for _, path := range []string{"/", "/repositories", "/repositories/a/b", "/repositories/c/new", "/jobs/1", "/consumption", "/tokens"} {
		got := w.send("GET", path, "", german)
		w.has(got.text, `lang="de"`, "Übersicht", "Anmelde"[:0]+"Abmelden")
		w.hasNot(got.text, "{}", "%!", "Sign out", "Repositories are", "<no value>")
	}
	w.has(w.send("GET", "/jobs/1", "", german).text, "1,50 $", "1.234 Zeilen")
	for header, want := range map[string]bool{"de": true, "en": false, "": false, "fr": false, "en,de": false, "de,en": true, "en;q=0.5, de;q=0.7": true, "de;q=0,en;q=0.1": false, "de_AT": true, "x;q=9,de;q=x": true} {
		if isGerman(header) != want {
			t.Error(header)
		}
	}
	// Without a choice, the page follows the system.
	w.has(w.get("/web.css"), "color-scheme: light dark;", `:root[data-theme="light"] { color-scheme: light; }`, `:root[data-theme="dark"] { color-scheme: dark; }`)
	w.has(w.get("/"), `data-theme="auto"`)
	for theme, known := range map[string]bool{"dark": true, "auto": true, "x": false, "": false} {
		got := w.send("POST", "/theme", "theme="+theme, func(r *http.Request) { r.Header.Set("Referer", "http://127.0.0.1:8080/jobs/1?show=high") })
		if (got.status == 303) != known || known && got.head.Get("Location") != "/jobs/1?show=high" {
			t.Error(theme, got)
		}
	}
	for _, from := range []string{"//evil.example/x", "http://a//evil.example", "http://a/\\evil.example", "javascript:x", ""} {
		got := w.send("POST", "/theme", "theme=dark", func(r *http.Request) { r.Header.Set("Referer", from) })
		if where := got.head.Get("Location"); strings.HasPrefix(where, "//") || strings.Contains(where, `\`) {
			t.Error(from, where)
		}
	}
	page := w.send("GET", "/", "", func(r *http.Request) { r.Header.Set("Cookie", w.cookie+"; "+themeCookie+"=dark") })
	w.has(page.text, `data-theme="dark"`)
	page = w.send("GET", "/", "", func(r *http.Request) { r.Header.Set("Cookie", w.cookie+"; "+themeCookie+`="><script>`) })
	w.has(page.text, `data-theme="auto"`)
}

// @relation(REV-093, scope=function)
func TestTimeUntilALimitStartsAnew(t *testing.T) {
	now := time.Date(2027, 1, 20, 12, 0, 0, 0, time.Local)
	for _, one := range []struct {
		name           string
		left           time.Duration
		english, other string
	}{
		{"5 hours", 85 * time.Minute, "(in 1h 25m)", "(in 1h 25m)"}, {"5 hours", 5 * time.Second, "(in 1m)", "(in 1m)"}, {"5 hours", time.Hour, "(in 1h 0m)", "(in 1h 0m)"},
		{"week", 6*24*time.Hour + 3*time.Hour - 30*time.Second, "(in 6d 3h 0m)", "(in 6d 3h 0m)"}, {"month", 12 * 24 * time.Hour, "(in 12 days)", "(in 12 Tagen)"},
		{"month", 24 * time.Hour, "(in 1 day)", "(in 1 Tag)"}, {"month", 13 * time.Hour, "(in 1 day)", "(in 1 Tag)"}, {"month", 20 * time.Minute, "(in 20m)", "(in 20m)"},
	} {
		resets := now.Add(one.left)
		for language, want := range map[string]string{"en": one.english, "de": one.other} {
			if got := (&frame{Language: language, now: now}).Left(view.Limit{Name: one.name, Resets: &resets}); got != want {
				t.Errorf("%s, %v: %s instead of %s", one.name, one.left, got, want)
			}
		}
	}
}

// @relation(REV-048, scope=function)
func TestWhatRanInARepository(t *testing.T) {
	w := begin(t, "web: {open_to_everyone: true}\n")
	ctx := t.Context()
	w.has(w.get("/repositories/a/b"), "Nothing has run yet.")
	w.reviewed(1, nasty)
	w.reviewed(2, nasty)
	const evil = "<b>evil"
	for i, one := range []store.Order{{Number: 3, Comment: 70, Deep: true}, {Number: 4}} { // by a comment, and on the web page
		one.Repository, one.Head, one.Requested, one.Ready = 1, "x", true, w.now
		if _, _, err := w.store.Add(ctx, one, w.now); err != nil {
			t.Fatal(err)
		}
		job := must(w.store.Claim(ctx, w.now, time.Hour))
		if err := errors.Join(w.store.Spend(ctx, job.Lease, store.Used{Model: "claude-opus-5-6"}, 4*store.Dollar, w.now), w.store.Spend(ctx, job.Lease, store.Used{Model: "claude-haiku-5-5"}, store.Dollar/4, w.now),
			w.store.Finish(ctx, job.Lease, "done", "")); err != nil {
			t.Fatal(i, err)
		}
	}
	if err := errors.Join(w.store.FinishCommand(ctx, 1, 70, 3, "review deep", "mole", "", w.now), w.store.FinishCommand(ctx, 1, 71, 3, "help", evil, "", w.now),
		w.store.FinishCommand(ctx, 1, 72, 3, "help", evil, "", w.now)); err != nil {
		t.Fatal(err)
	}
	page := w.get("/repositories/a/b")
	cells := func(name, author, times string, rest ...string) {
		t.Helper()
		row := `<tr><th scope="row">` + name + `</th><td data-label="Started by:">` + author + `</td><td class="right" data-label="Times:">` + times + `</td><td data-label="Models:">` + strings.Join(rest, "")
		w.has(page, row)
	}
	const both = `<span class="line">claude-opus-5-6: 1 ×, 4.00 $</span><br><span class="line">claude-haiku-5-5: 1 ×, 0.25 $</span></td><td class="right" data-label="Cost:">4.25 $`
	cells("automatic review", "ClawDigger", "2", `<span class="line">claude-sonnet-5-6: 2 ×, 3.00 $</span></td><td class="right" data-label="Cost:">3.00 $`)
	cells("<code>review deep</code>", "mole", "1", both)
	cells("<code>review</code>", "web page", "1", both)
	cells("<code>help</code>", "&lt;b&gt;evil", "2", "none")
	// The list of repositories has those where the service is active, with their cost.
	list := w.get("/repositories")
	w.has(list, "11.50 $", `href="/repositories/a/b"`)
}

// @relation(REV-072, scope=function)
func TestWhichReviewsCanBeStarted(t *testing.T) {
	for name, one := range map[string]struct {
		order  store.Order
		change func(*world, *store.Job) error // of one that has begun to run
		can    bool
	}{
		"waits for pushes": {store.Order{}, nil, true}, "on request": {store.Order{Requested: true}, nil, false},
		"next attempt": {store.Order{}, func(w *world, job *store.Job) error {
			return w.store.Retry(w.Context(), job.Lease, w.now.Add(time.Hour), "down")
		}, true},
		"batch": {store.Order{}, func(w *world, job *store.Job) error {
			return errors.Join(w.store.Keep(w.Context(), job.Lease, store.Kept{Model: "m", Marker: "x", Batched: w.now}), w.store.Postpone(w.Context(), job.Lease, w.now.Add(time.Minute), "the answer comes in a batch"))
		}, true},
		"merge conflict": {store.Order{}, func(w *world, job *store.Job) error {
			return w.store.Postpone(w.Context(), job.Lease, w.now.Add(time.Minute), store.Conflict)
		}, true},
		"limit": {store.Order{}, func(w *world, job *store.Job) error {
			return w.store.Postpone(w.Context(), job.Lease, w.now.Add(time.Hour), store.LimitMark+"0.50 $ are left")
		}, false},
		"runs": {store.Order{}, func(*world, *store.Job) error { return nil }, false},
		"paused": {store.Order{}, func(w *world, job *store.Job) error {
			return errors.Join(w.store.Retry(w.Context(), job.Lease, w.now.Add(time.Hour), "down"), w.store.Pause(w.Context(), 1, w.now))
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			w := begin(t, "web: {open_to_everyone: true}\n")
			order := one.order
			order.Repository, order.Number, order.Head, order.Title, order.Ready = 1, 5, "abc", "T", w.now
			if one.change == nil {
				order.Ready = w.now.Add(5 * time.Minute)
			}
			id, _, err := w.store.Add(t.Context(), order, w.now)
			if err != nil {
				t.Fatal(err)
			}
			if one.change != nil {
				if err := one.change(w, must(w.store.Claim(t.Context(), w.now, time.Hour))); err != nil {
					t.Fatal(err)
				}
			}
			address := fmt.Sprintf("/jobs/%d", id)
			for _, path := range []string{"/", address} {
				page := w.get(path)
				if strings.Contains(page, `method="post" action="`+address+`"`) != one.can || strings.Contains(page, "Start now") != one.can {
					t.Errorf("%s: the button is %v", path, !one.can)
				}
				w.hasNot(page, store.LimitMark)
			}
			if !one.can {
				return
			}
			if got := w.send("POST", address, "action=start", nil); got.status != 303 {
				t.Error(got)
			}
			latest := must(w.store.Latest(t.Context(), 1, 5))
			if !latest.Requested || latest.Head != "abc" {
				t.Errorf("%+v", latest)
			}
			if job, err := w.store.Claim(t.Context(), w.now, time.Hour); job == nil || err != nil {
				t.Error("it does not start at once", err)
			}
		})
	}
}

// @relation(REV-076, scope=function)
func TestBothWaysToStop(t *testing.T) {
	for action, want := range map[string]string{"stop": store.Stopped, "abort": store.Aborted} {
		w := begin(t, "web: {open_to_everyone: true}\n")
		ctx := t.Context()
		job := w.offer(1, 1)
		if err := w.store.StartWhole(ctx, job, store.Start{At: w.now, Batch: true}, func(m store.Money) store.Money { return m / 2 }, w.now); err != nil {
			t.Fatal(err)
		}
		w.hasNot(w.get("/repositories/a/b"), "Stop at once") // nothing has begun that could be given up
		held := must(w.store.Claim(ctx, w.now, time.Hour))
		wide := store.Limit{Amount: 99 * store.Dollar}
		if verdict, err := w.store.BeginPart(ctx, held.Lease, 1, store.Dollar, store.Limits{FiveHours: wide, Week: wide, Month: wide, MonthStartsOn: 1}, w.now); err != nil || !verdict.Start {
			t.Fatal(verdict, err)
		}
		if err := w.store.Ordered(ctx, held.Lease, store.Batch{ID: "b1", Job: job, Model: "m"}, store.Dollar, store.Place{Part: store.AnswersOf(1)}, []byte(`{"batch":"b1"}`)); err != nil {
			t.Fatal(err)
		}
		page := w.get("/repositories/a/b")
		w.has(page, fmt.Sprintf(`<button name="action" value="stop-%d">Stop</button><button name="action" value="abort-%d">Stop at once</button><span class="info" tabindex="0" role="button" aria-label="What is the difference?"`, job, job),
			"<strong>Stop:</strong> No new part begins.", "<strong>Stop at once:</strong> Parts that have begun are given up, too.", "Waiting batches are taken back")
		if got := w.send("POST", "/repositories/a/b", fmt.Sprintf("action=%s-%d", action, job), nil); got.status != 303 {
			t.Error(got)
		}
		if state := must(w.store.Whole(ctx, job)); state.Ended != want {
			t.Errorf("%s: %+v", action, state)
		}
		if gone := must(w.store.Abandoned(ctx)); (len(gone) == 1) != (action == "abort") {
			t.Error(action, "takes back", gone)
		}
	}
}

func TestWithoutASignIn(t *testing.T) {
	settings := must(config.Parse("github: {app_id: 1, private_key_file: /k}\nrepositories: [a/b]\n"))
	if _, err := New(settings, nil, time.Now); err == nil || !strings.Contains(err.Error(), "web.sign_in is missing") {
		t.Error("everybody can use it", err)
	}
	w := begin(t, "web: {open_to_everyone: true}\n")
	page := w.get("/")
	w.hasNot(page, "Sign out")
	w.has(w.get("/tokens"), "There are only access tokens if the web page has a sign-in.")
	if got := w.send("POST", "/repositories/c/d", "action=quiet", nil); got.status != 303 {
		t.Error(got)
	}
	if got := w.send("POST", "/tokens", "action=create", nil); got.status != 400 {
		t.Error(got)
	}
}

func TestCoordinatorDoesNotAnswer(t *testing.T) {
	settings := must(config.Parse("github: {app_id: 1, private_key_file: /k}\nrepositories: [a/b]\nweb: {open_to_everyone: true}\ndesk: " + t.TempDir() + "\n"))
	w := &world{T: t, page: must(New(settings, nil, time.Now))}
	if got := w.send("GET", "/", "", nil); got.status != 503 || !strings.Contains(got.text, "does not answer") {
		t.Error(got)
	}
}

func TestEveryTextHasATranslation(t *testing.T) {
	used := regexp.MustCompile(`\.(?:T|Plain) "([^"]+)"`)
	entries, err := pageFiles.ReadDir("pages")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		data := must(pageFiles.ReadFile("pages/" + entry.Name()))
		for _, match := range used.FindAllStringSubmatch(string(data), -1) {
			if german[match[1]] == "" {
				t.Errorf("%s: no German text for %q", entry.Name(), match[1])
			}
		}
	}
	for text, translated := range german {
		if strings.Count(text, "{}") != strings.Count(translated, "{}") {
			t.Errorf("%q and %q", text, translated)
		}
	}
}

func TestShares(t *testing.T) {
	for high, want := range map[float64]float64{0: 0.1, 0.5: 0.1, 0.51: 0.2, 3: 1, 26: 10, 1000: 200} {
		if got := step(high); got < want*0.99 || got > want*1.01 {
			t.Errorf("%v: %v instead of %v", high, got, want)
		}
	}
	if isNewer("1.10.0", "1.9.9") != "yes" || isNewer("1.9.9", "1.9.9") != "no" || isNewer("", "1.0.0") != "" || isNewer("1.0.0", "0.0.0") != "" || isNewer("x", "1.0.0") != "" {
		t.Error("versions")
	}
}

// @relation(REV-950, scope=function)
func TestEverythingThatNeedsAPerson(t *testing.T) {
	w := begin(t, "web: {open_to_everyone: true}\n")
	ctx := t.Context()
	if err := errors.Join(w.store.Activate(ctx, 2, store.Publish), w.store.KeepInstalled(ctx, "https://github.com", []platform.Installed{{Number: 1, Name: "a/b"}}, w.now),
		w.store.KeepSetup(ctx, 1, store.Setup{Exists: true, File: ".clawdigger.yml", Overruled: ".clawdigger/settings.yml", Unknown: []config.Unknown{{Line: 3, Name: "odd_entry"}}})); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.store.Add(ctx, store.Order{Repository: 1, Number: 21, Head: "f", Title: "Fails", Ready: w.now}, w.now); err != nil {
		t.Fatal(err)
	}
	held := must(w.store.Claim(ctx, w.now, time.Hour))
	clear := `{"verdict":"clear","findings":[],"usage":{"input":1,"output":34,"calls":2},"reports":[]}`
	unwritten, refused := w.reviewed(22, clear), w.reviewed(23, clear)
	if err := errors.Join(w.store.Finish(ctx, held.Lease, "failed", "the model is gone"), w.store.EndPost(ctx, unwritten, "failed", "POST /x: 500 down"),
		w.store.EndPost(ctx, refused, "failed", `the GitHub App has no permission "Pull requests: Read and write" in a/b`)); err != nil {
		t.Fatal(err)
	}
	page := w.get("/")
	w.has(page, "things need a person", "a/b#21</a> failed", "the model is gone", "a/b#22</a> could not be written to GitHub", "POST /x: 500 down",
		"lacks a permission in", "It needs “Pull requests: Read and write”", "The GitHub App is not installed in", "has two settings files", "Only .clawdigger.yml counts, and .clawdigger/settings.yml has no effect", "odd_entry")
	w.hasNot(page, "Nothing.")
}

// A typing error in the settings must be seen, although the service has never reached that repository.
//
// @relation(REV-950, scope=function)
func TestRepositoryThatNobodyReaches(t *testing.T) {
	w := begin(t, "", "a/typo")
	w.signIn()
	w.has(w.get("/"), "The GitHub App is not installed in", `href="/repositories/a/typo"`)
	w.has(w.get("/repositories"), "a/typo")
	page := w.get("/repositories/a/typo")
	w.has(page, "a/typo")
	w.hasNot(page, `value="pause"`, `value="deep"`) // nothing of that would work
	if page := w.get("/tokens"); strings.Contains(page, "a/typo") {
		t.Error("a token cannot belong to it")
	}
}

func TestFailedOrderSaysSo(t *testing.T) {
	w := begin(t, "web: {open_to_everyone: true}\n")
	w.down = errors.New("GitHub is down")
	got := w.send("POST", "/repositories/a/b", "action=deep", nil)
	if got.status != 502 || !strings.Contains(got.text, "This did not work") || strings.Contains(got.text, "does not answer") || strings.Contains(got.text, "GitHub is down") {
		t.Error(got)
	}
}

// No statement depends on a colour alone.
//
// @relation(REV-953, scope=function)
func TestSeverityInWords(t *testing.T) {
	w := begin(t, "web: {open_to_everyone: true}\n")
	page := w.get(fmt.Sprintf("/jobs/%d", w.reviewed(5, nasty)))
	for pattern, count := range map[string]int{`<p class="level[^"]*">(?:<svg.*?</svg>|<[^>]*>)*<span class="first">high</span></p>`: 1, `<p class="level">Clean code</p>`: 1, `<li><strong class="first">low</strong>: `: 2} {
		if found := regexp.MustCompile(pattern).FindAllString(page, -1); len(found) != count {
			t.Errorf("%s: %d\n%.9000s", pattern, len(found), page[strings.Index(page, "<main"):])
		}
	}
}

// @relation(REV-951, scope=function)
func TestProgress(t *testing.T) {
	w := begin(t, "web: {open_to_everyone: true}\n")
	ctx := t.Context()
	if _, _, err := w.store.Add(ctx, store.Order{Repository: 1, Number: 15, Head: "y", Title: "Runs", Ready: w.now}, w.now); err != nil {
		t.Fatal(err)
	}
	held := must(w.store.Claim(ctx, w.now, time.Hour))
	w.has(w.get("/"), "It has just begun.")
	if err := w.store.KeepProgress(ctx, held.Lease, []byte(`{"steps":["Static analysers","Search line by line","Counter-check"],"done":1,"found":["a"],"dropped":[],"decided":false}`)); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", fmt.Sprintf("/jobs/%d", held.Job)} {
		w.has(w.get(path), `<li class="done"><i></i><span>Static analysers`, `<li class="now" aria-current="step"><i></i><span><strong>Search line by line`, `<li class="todo"><i></i><span>Counter-check`)
	}
	if err := w.store.Finish(ctx, held.Lease, "skipped", "x"); err != nil {
		t.Fatal(err)
	}
	whole := w.offer(1, 1, 1)
	if err := w.store.StartWhole(ctx, whole, store.Start{At: w.now}, func(m store.Money) store.Money { return m / 2 }, w.now); err != nil {
		t.Fatal(err)
	}
	held = must(w.store.Claim(ctx, w.now, time.Hour))
	if verdict, err := w.store.BeginPart(ctx, held.Lease, 1, store.Dollar, store.Limits{FiveHours: store.Limit{Amount: 99 * store.Dollar}, Week: store.Limit{Amount: 99 * store.Dollar},
		Month: store.Limit{Amount: 99 * store.Dollar}, MonthStartsOn: 1}, w.now); err != nil || !verdict.Start {
		t.Fatal(verdict, err)
	}
	if err := w.store.KeepPart(ctx, held.Lease, 1, []byte("{}"), 1); err != nil {
		t.Fatal(err)
	}
	w.has(w.get("/"), "1 of 3 parts are finished")
}

// offer a review of a whole repository with parts of so many dollars.
func (w *world) offer(dollars ...float64) int64 {
	w.Helper()
	job, err := w.store.Estimate(w.Context(), store.Order{Repository: 1, Head: "w", Title: "Whole"}, w.now)
	if err != nil {
		w.Fatal(err)
	}
	held := must(w.store.Claim(w.Context(), w.now, time.Hour))
	parts := []store.Part{}
	for _, one := range dollars {
		parts = append(parts, store.Part{Lines: 9, Files: []string{"x"}, Estimate: store.Money(one * float64(store.Dollar))})
	}
	if err := w.store.Offer(w.Context(), held.Lease, "claude-sonnet-5-6", parts, nil); err != nil {
		w.Fatal(err)
	}
	return job
}

var mostField = regexp.MustCompile(`name="most" value="([^"]*)"`)

func TestCrookedEstimatesStart(t *testing.T) {
	for _, dollars := range []float64{3.0071, 3.005, 3.004999, 2.999999, 0.000001, 12.345678} {
		for _, batch := range []string{"", "on"} {
			w := begin(t, "web: {open_to_everyone: true}\n")
			w.offer(dollars)
			page := w.get("/repositories/a/b")
			most := mostField.FindStringSubmatch(page)
			if most == nil {
				t.Fatal(page)
			}
			form := url.Values{"action": {"start-1"}, "most": {most[1]}}
			if batch != "" {
				form.Set("batch", batch)
			}
			got := w.send("POST", "/repositories/a/b", form.Encode(), nil)
			if held, err := w.store.Claim(t.Context(), w.now, time.Hour); held == nil || err != nil {
				t.Errorf("%f %q with most %s does not start: %d %.300s %v", dollars, batch, most[1], got.status, got.text, err)
			}
		}
	}
}

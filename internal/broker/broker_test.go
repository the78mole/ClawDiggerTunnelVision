package broker

// @relation(REV-019, scope=file)

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/control"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/github"
)

type access map[string]control.Access

func (a access) Access(name string) control.Access { return a[strings.ToLower(name)] }

// start gives a broker in front of an invented GitHub, and the rights that were asked for.
func start(t *testing.T, granted string, claude http.Handler) (*httptest.Server, *[]string) {
	t.Helper()
	asked := &[]string{}
	fake := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/installation"):
			fmt.Fprintf(w, `{"id": 5, "account": {"login": "a"}, "permissions": %s}`, granted)
		case strings.HasSuffix(r.URL.Path, "/access_tokens"):
			var body struct {
				Repositories []string
				Permissions  map[string]string
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			rights, _ := json.Marshal(body.Permissions)
			*asked = append(*asked, strings.Join(body.Repositories, " ")+" "+string(rights))
			if _, statuses := body.Permissions["statuses"]; statuses {
				w.WriteHeader(422)
				fmt.Fprint(w, `{"message": "no right"}`)
				return
			}
			fmt.Fprintf(w, `{"token": "ghs_x", "expires_at": %q, "permissions": %s}`, time.Now().Add(time.Hour).Format(time.RFC3339), rights)
		case strings.HasSuffix(r.URL.Path, "/app"):
			fmt.Fprint(w, `{"slug": "digger"}`)
		default:
			fmt.Fprint(w, `[]`)
		}
	}))
	t.Cleanup(fake.Close)
	before := http.DefaultTransport
	http.DefaultTransport = fake.Client().Transport // the address of GitHub is always HTTPS
	t.Cleanup(func() { http.DefaultTransport = before })
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	app, err := github.New(fake.URL, 7, string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})), []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	if claude == nil {
		claude = http.NotFoundHandler()
	}
	server := httptest.NewServer(Handler(app, access{"a/b": control.Full, "a/ending": control.Ending, "x/active": control.Full}, claude))
	t.Cleanup(server.Close)
	return server, asked
}

func ask(t *testing.T, server *httptest.Server, body string) (int, string) {
	t.Helper()
	answer, err := server.Client().Post(server.URL+"/v1/token", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer answer.Body.Close()
	text, _ := io.ReadAll(answer.Body)
	return answer.StatusCode, string(text)
}

func TestTokensByPurpose(t *testing.T) {
	server, asked := start(t, `{"repository_advisories": "write"}`, nil)
	for purpose, rights := range map[string]string{
		"read":        `{"contents":"read","metadata":"read","pull_requests":"read"}`,
		"comment":     `{"metadata":"read","pull_requests":"write"}`,
		"close":       `{"contents":"write","metadata":"read","pull_requests":"write"}`,
		"issue":       `{"issues":"write","metadata":"read"}`,
		"react":       `{"issues":"write","metadata":"read","pull_requests":"write"}`,
		"check":       `{"checks":"write","metadata":"read"}`,
		"read-checks": `{"checks":"read","metadata":"read"}`,
		"advise":      `{"metadata":"read","repository_advisories":"write"}`,
	} {
		*asked = nil
		status, text := ask(t, server, `{"repository": "a/b", "purpose": "`+purpose+`"}`)
		if status != 200 || !strings.Contains(text, `"token":"ghs_x"`) || len(*asked) != 1 || (*asked)[0] != "b "+rights {
			t.Error(purpose, status, text, *asked)
		}
	}
	// The service must see the status of GitHub, because some rights are optional.
	if status, text := ask(t, server, `{"repository": "a/b", "purpose": "read-statuses"}`); status != 502 || !strings.Contains(text, `"status":422`) {
		t.Error(status, text)
	}
}

// @relation(REV-906, scope=function)
func TestOnlyForNamedAccounts(t *testing.T) {
	server, asked := start(t, `{}`, nil)
	if status, text := ask(t, server, `{"repository": "x/active", "purpose": "read"}`); status != 502 || !strings.Contains(text, `"status":403`) || !strings.Contains(text, "github.accounts") || len(*asked) != 0 {
		t.Error(status, text, *asked)
	}
}

func TestOnlyAPersonAsksAgainForAMissingRight(t *testing.T) {
	server, asked := start(t, `{}`, nil)
	for fresh, requests := range []int{1, 1, 2} {
		if status, text := ask(t, server, fmt.Sprintf(`{"repository": "a/b", "purpose": "read-statuses", "fresh": %v}`, fresh == 2)); status != 502 || !strings.Contains(text, `"status":422`) || len(*asked) != requests {
			t.Error(status, text, *asked)
		}
	}
}

func TestRightsOfTheApp(t *testing.T) {
	want := github.Permissions{"checks": "write", "contents": "read", "issues": "write", "metadata": "read",
		"pull_requests": "write", "statuses": "read"}
	for range 20 { // in any order of the purposes
		if got := Rights(false); !maps.Equal(got, want) {
			t.Fatal(got)
		}
	}
	want["contents"] = "write"
	if got := Rights(true); !maps.Equal(got, want) {
		t.Error(got)
	}
}

func TestNoToken(t *testing.T) {
	server, asked := start(t, `{"repository_advisories": "read"}`, nil)
	for body, want := range map[string]int{
		`{"repository": "a/other", "purpose": "read"}`:                                   403,
		`{"repository": "a/other", "purpose": "advise"}`:                                 403,
		`{"repository": "a/ending", "purpose": "comment"}`:                               403,
		`{"repository": "a/ending", "purpose": "close"}`:                                 403,
		`{"repository": "a/ending", "purpose": "advise"}`:                                403,
		`{"repository": "a/b", "purpose": "advise"}`:                                     502, // the app has no right
		`{"repository": "a/b", "purpose": "admin"}`:                                      400,
		`{"repository": "a/b", "purpose": ""}`:                                           400,
		`{"repository": "a/b"}`:                                                          400,
		`{"repository": "a/b", "purpose": "read", "permissions": {"contents": "write"}}`: 400,
		`{"repository": "a/b", "purpose": "read"} {}`:                                    400,
		`{"repository": "a/../b", "purpose": "read"}`:                                    400,
		`{"repository": ["a/b"], "purpose": "read"}`:                                     400,
		``:   400,
		`[]`: 400,
		`{"repository": "a/b", "purpose": "` + strings.Repeat("x", maxQuestion) + `"}`: 400,
	} {
		if status, text := ask(t, server, body); status != want || strings.Contains(text, "ghs_") {
			t.Errorf("%.80s: %d %s", body, status, text)
		}
	}
	if len(*asked) != 0 {
		t.Error("GitHub was asked for a token:", *asked)
	}
	for _, purpose := range []string{"read", "check"} {
		if status, _ := ask(t, server, `{"repository": "a/ending", "purpose": "`+purpose+`"}`); status != 200 {
			t.Error("what has begun cannot be finished:", purpose, status)
		}
	}
}

func TestUncheckedTextIsNotLogged(t *testing.T) {
	server, _ := start(t, `{}`, nil)
	var out bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	defer slog.SetDefault(before)
	for _, body := range []string{
		`{"repository": "a/b\nEVIL", "purpose": "read"}`, `{"repository": "EVIL", "purpose": "read"}`,
		`{"repository": "a/b", "purpose": "read\nEVIL"}`, `{"repository": "a/other", "purpose": "EVIL"}`, `EVIL`,
	} {
		if status, _ := ask(t, server, body); status != 400 {
			t.Error(body, status)
		}
	}
	server.Close() // waits for the requests
	if strings.Contains(out.String(), "EVIL") {
		t.Error(out.String())
	}
}

func TestOnlyKnownAddresses(t *testing.T) {
	server, _ := start(t, `{}`, nil)
	for path, want := range map[string]int{"/v1/app": 200, "/v1/repositories": 200, "/v1/token": 405, "/": 404, "/v1/key": 404} {
		answer, err := server.Client().Get(server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		answer.Body.Close()
		if answer.StatusCode != want {
			t.Error(path, answer.StatusCode)
		}
	}
}

func TestClaude(t *testing.T) {
	var got *http.Request
	var body string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		got, body = r, string(data)
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(429)
		fmt.Fprint(w, "slow down")
	}))
	defer api.Close()
	claude, err := Claude(api.URL, "sk-real")
	if err != nil {
		t.Fatal(err)
	}
	server, _ := start(t, `{}`, claude)
	send := func(method, path string) (*http.Response, string) {
		got, body = nil, ""
		request, _ := http.NewRequest(method, server.URL+"/claude"+path, strings.NewReader("{}"))
		request.Header.Set("X-Api-Key", "other")
		request.Header.Set("Authorization", "Bearer other")
		request.Header.Set("Anthropic-Workspace-Id", "other")
		request.Header.Set("Anthropic-Version", "2023-06-01")
		answer, err := server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer answer.Body.Close()
		text, _ := io.ReadAll(answer.Body)
		return answer, string(text)
	}
	for _, one := range []string{"POST /v1/messages", "POST /v1/messages/batches", "GET /v1/messages/batches/msgbatch_1",
		"GET /v1/messages/batches/msgbatch_1/results", "POST /v1/messages/batches/msgbatch_1/cancel"} {
		method, path, _ := strings.Cut(one, " ")
		answer, text := send(method, path)
		if got == nil {
			t.Error(one, "does not arrive")
			continue
		}
		if answer.StatusCode != 429 || answer.Header.Get("Retry-After") != "7" || text != "slow down" {
			t.Error(one, answer.StatusCode, text)
		}
		want, _ := url.Parse(api.URL)
		if got.URL.Path != path || got.Host != want.Host || body != "{}" || got.Header.Get("Anthropic-Version") != "2023-06-01" {
			t.Error(one, got.URL, got.Host, body)
		}
		if got.Header.Get("X-Api-Key") != "sk-real" || got.Header.Get("Authorization") != "" ||
			got.Header.Get("Anthropic-Workspace-Id") != "" || got.Header.Get("X-Forwarded-For") != "" {
			t.Error(one, got.Header)
		}
	}
	for _, one := range []string{"GET /v1/messages", "GET /v1/models", "POST /v1/files", "GET /v1/organizations/api_keys",
		"DELETE /v1/messages/batches/msgbatch_1", "POST /v1/messages?beta=true", "GET /v1/messages/batches",
		"GET /v1/messages/batches/a%2F..%2F..%2Fmodels", "GET /v1/messages/batches/x/results/y"} {
		method, path, _ := strings.Cut(one, " ")
		if answer, _ := send(method, path); got != nil || answer.StatusCode != 403 {
			t.Error(one, answer.StatusCode)
		}
	}
}

func TestClaudeAnswersAtOnce(t *testing.T) {
	finish := make(chan struct{})
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "first")
		w.(http.Flusher).Flush()
		<-finish
	}))
	defer api.Close()
	defer close(finish)
	claude, _ := Claude(api.URL, "k")
	server, _ := start(t, `{}`, claude)
	answer, err := server.Client().Post(server.URL+"/claude/v1/messages", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	defer answer.Body.Close()
	first := make([]byte, 5)
	if _, err := io.ReadFull(answer.Body, first); err != nil || string(first) != "first" {
		t.Error(string(first), err)
	}
}

func TestClaudeSizeLimit(t *testing.T) {
	claude, _ := Claude("http://127.0.0.1:1", "k")
	r := httptest.NewRequest("POST", "/v1/messages", nil)
	r.ContentLength = maxRequest + 1
	w := httptest.NewRecorder()
	claude.ServeHTTP(w, r)
	if w.Code != 413 {
		t.Error(w.Code)
	}
}

func TestClaudeSaysWhetherARequestHasLeft(t *testing.T) {
	silent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		connection, _, err := http.NewResponseController(w).Hijack()
		if err == nil {
			_ = connection.Close()
		}
	}))
	defer silent.Close()
	liar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Header().Set(NotSent, "true") }))
	defer liar.Close()
	for address, want := range map[string]struct {
		status int
		header string
	}{"http://127.0.0.1:1": {502, "true"}, silent.URL: {502, ""}, liar.URL: {200, ""}} {
		handler, err := Claude(address, "k")
		if err != nil {
			t.Fatal(err)
		}
		answer := httptest.NewRecorder()
		handler.ServeHTTP(answer, httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader("{}")))
		if answer.Code != want.status || answer.Header().Get(NotSent) != want.header {
			t.Error(address, answer.Code, answer.Header())
		}
	}
}

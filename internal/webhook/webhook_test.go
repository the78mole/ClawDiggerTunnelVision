package webhook

// @relation(REV-002, REV-019, REV-123, scope=file)

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/wake"
)

const secret = "ssssssssssssssssssssssssssssssss"

func sign(key, body string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func start(t *testing.T) (*httptest.Server, string, *receiver) {
	t.Helper()
	folder := t.TempDir()
	handler, err := Handler(secret, wake.Folder(folder))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server, folder, handler.(*receiver)
}

func send(t *testing.T, server *httptest.Server, event, body string, change func(*http.Request)) int {
	t.Helper()
	request, err := http.NewRequest("POST", server.URL+Path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-GitHub-Event", event)
	request.Header.Set("X-Hub-Signature-256", sign(secret, body))
	if change != nil {
		change(request)
	}
	answer, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer answer.Body.Close()
	return answer.StatusCode
}

func named(t *testing.T, folder string) string {
	t.Helper()
	found, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, entry := range found {
		names = append(names, entry.Name())
	}
	return strings.Join(names, " ")
}

const opened = `{"action": "opened", "repository": {"full_name": "A/b"}, "sender": {"type": "User"}}`

func TestSignatureOfTheDocumentation(t *testing.T) {
	signature, ok := parse("sha256=757107ea0eb2509fc211221cce984b8a37570b6d7586c22c46f4379c8b043e17")
	key := []byte("It's a Secret to Everybody")
	if !ok || !signed(key, []byte("Hello, World!"), signature) || signed(key, []byte("Hello, World?"), signature) {
		t.Error("the example of GitHub does not fit")
	}
}

func TestSignedWebhookNamesItsRepository(t *testing.T) {
	server, folder, _ := start(t)
	for range 2 {
		if status := send(t, server, "pull_request", opened, nil); status != 202 {
			t.Error(status)
		}
	}
	if got := named(t, folder); got != "a%2Fb" {
		t.Error(got)
	}
}

func TestRefusedRequestsHaveNoEffect(t *testing.T) {
	server, folder, _ := start(t)
	header := func(value string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set("X-Hub-Signature-256", value) }
	}
	for name, one := range map[string]struct {
		change func(*http.Request)
		want   int
	}{
		"other secret":   {header(sign(strings.Repeat("x", 32), opened)), 401},
		"other body":     {header(sign(secret, opened+" ")), 401},
		"no signature":   {func(r *http.Request) { r.Header.Del("X-Hub-Signature-256") }, 401},
		"short":          {header("sha256=00"), 401},
		"no hex":         {header("sha256=" + strings.Repeat("zz", 32)), 401},
		"sha1":           {header("sha1=" + strings.Repeat("00", 20)), 401},
		"root":           {func(r *http.Request) { r.URL.Path = "/" }, 404},
		"below":          {func(r *http.Request) { r.URL.Path = Path + "/" }, 404},
		"query":          {func(r *http.Request) { r.URL.RawQuery = "x=1" }, 404},
		"GET":            {func(r *http.Request) { r.Method = "GET" }, 405},
		"unknown length": {func(r *http.Request) { r.ContentLength = -1 }, 411},
	} {
		if status := send(t, server, "pull_request", opened, one.change); status != one.want {
			t.Errorf("%s: %d instead of %d", name, status, one.want)
		}
	}
	if got := named(t, folder); got != "" {
		t.Error(got)
	}
}

func TestSizeLimit(t *testing.T) {
	server, folder, _ := start(t)
	fill := func(size int) string { return opened + strings.Repeat(" ", size-len(opened)) }
	if status := send(t, server, "pull_request", fill(MaxBody), nil); status != 202 {
		t.Error("the largest allowed body is refused:", status)
	}
	_ = os.Remove(folder + "/a%2Fb")
	// Only the header, so that nothing of the body can have been read.
	connection, err := net.Dial("tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	_, _ = io.WriteString(connection, "POST /webhook HTTP/1.1\r\nHost: x\r\nContent-Length: 5242881\r\nX-Hub-Signature-256: "+sign(secret, "")+"\r\n\r\n")
	_ = connection.SetReadDeadline(time.Now().Add(5 * time.Second))
	start := make([]byte, 12)
	if _, err := io.ReadFull(connection, start); err != nil || string(start) != "HTTP/1.1 413" {
		t.Error(string(start), err)
	}
	if got := named(t, folder); got != "" {
		t.Error(got)
	}
}

func TestOnlyWhatMattersStartsALook(t *testing.T) {
	event := func(action, more string) string {
		return `{"action": "` + action + `", "repository": {"full_name": "a/b"}, "sender": {"type": "User"}` + more + `}`
	}
	const pull = `, "issue": {"pull_request": {"url": "x"}}`
	for _, one := range []struct {
		event, body string
		looks       bool
	}{
		{"pull_request", event("synchronize", ""), true},
		{"pull_request", event("labeled", ""), false},
		{"pull_request_review_thread", event("resolved", ""), true},
		{"issue_comment", event("created", pull), true},
		{"issue_comment", event("edited", pull), false},
		{"issue_comment", event("created", pull+`, "sender": {"type": "Bot"}`), false},
		{"issue_comment", event("created", `, "issue": {}`), false},
		{"issue_comment", event("created", ""), false},
		{"ping", `{"zen": "x"}`, false},
		{"", event("opened", ""), false},
		{"pull_request", `{"action": "opened", "repository": {"full_name": "other/repo/x"}}`, false},
		{"pull_request", `{"action": "opened", "repository": {"full_name": "a/.."}}`, false},
		// Neither a note nor a line of its own in the log.
		{"pull_request", `{"action": "opened", "repository": {"full_name": "a/b\nINFO forged"}}`, false},
		{"pull_request", `{"action": "opened", "repository": {"full_name": "a/b\r\n"}}`, false},
		{"pull_request", `{"action": "opened", "repository": {"full_name": "` + strings.Repeat("-", 200_000) + `"}}`, false},
		{"pull_request", `{"action": "opened", "repository": null}`, false},
		{"pull_request", `{"action": "opened", "repository": {"full_name": 1}}`, false},
		{"pull_request", `{"action": ["opened"], "repository": {"full_name": "a/b"}}`, false},
		{"pull_request", `[]`, false},
		{"pull_request", ``, false},
		{"pull_request", "\xff", false},
		{"pull_request", strings.Repeat("[", 200_000), false},
	} {
		server, folder, _ := start(t)
		want, note := 200, ""
		if one.looks {
			want, note = 202, "a%2Fb"
		}
		if status := send(t, server, one.event, one.body, nil); status != want || named(t, folder) != note {
			t.Errorf("%s %.80s: %d, %q", one.event, one.body, status, named(t, folder))
		}
	}
}

type failing struct{}

func (failing) Name(string) error { return errors.New("full") }

func TestGitHubHearsThatNothingWasNoted(t *testing.T) {
	handler, _ := Handler(secret, failing{})
	server := httptest.NewServer(handler)
	defer server.Close()
	if status := send(t, server, "pull_request", opened, nil); status != 500 {
		t.Error(status)
	}
}

func TestShortSecretIsRefused(t *testing.T) {
	for _, short := range []string{"", secret[1:]} {
		if _, err := Handler(short, failing{}); err == nil {
			t.Errorf("%q is accepted", short)
		}
	}
}

func TestOnlyAFewBodiesAtOnce(t *testing.T) {
	server, _, handler := start(t)
	handler.patience = 50 * time.Millisecond
	for range parallel {
		handler.turns <- struct{}{}
	}
	if status := send(t, server, "pull_request", opened, nil); status != 503 {
		t.Error(status)
	}
	<-handler.turns
	if status := send(t, server, "pull_request", opened, nil); status != 202 {
		t.Error(status)
	}
}

func FuzzRepositoryOf(f *testing.F) {
	f.Add("pull_request", []byte(opened))
	f.Fuzz(func(t *testing.T, event string, body []byte) {
		if name := repositoryOf(event, body); strings.Count(name, "/") > 1 || strings.ContainsAny(name, "\n\x00%") {
			t.Errorf("%q", name)
		}
	})
}

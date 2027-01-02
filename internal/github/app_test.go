package github

// @relation(REV-019, scope=file)

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newKey(t *testing.T, bits int) (*rsa.PrivateKey, string) {
	t.Helper()
	t.Setenv("GODEBUG", "rsa1024min=0")
	key, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		t.Fatal(err)
	}
	return key, string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
}

type server struct {
	*httptest.Server
	app    *App
	asked  []string
	bodies []string
	answer func(w http.ResponseWriter, r *http.Request) bool // true: has answered
	rights string
}

func start(t *testing.T) *server {
	t.Helper()
	key, text := newKey(t, 2048)
	s := &server{rights: `{"contents": "read", "metadata": "read"}`}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.asked = append(s.asked, r.Method+" "+r.URL.RequestURI())
		if r.URL.Path != "/installation/repositories" {
			check(t, key, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		}
		if s.answer != nil && s.answer(w, r) {
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/installation"):
			fmt.Fprint(w, `{"id": 5, "account": {"login": "A"}, "permissions": {"contents": "write"}}`)
		case strings.HasSuffix(r.URL.Path, "/access_tokens"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			text, _ := json.Marshal(body)
			s.bodies = append(s.bodies, string(text))
			w.WriteHeader(201)
			fmt.Fprintf(w, `{"token": "t%d", "expires_at": %q, "permissions": %s}`, len(s.bodies),
				time.Now().Add(time.Hour).Format(time.RFC3339), s.rights)
		case r.URL.Path == "/app":
			fmt.Fprint(w, `{"slug": "digger"}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(s.Close)
	app, err := New("https://github.com", 7, text, []string{"a", "C"})
	if err != nil {
		t.Fatal(err)
	}
	app.api = s.URL
	s.app = app
	return s
}

// check is the way in which GitHub reads the proof.
func check(t *testing.T, key *rsa.PrivateKey, proof string) {
	t.Helper()
	parts := strings.Split(proof, ".")
	if len(parts) != 3 {
		t.Errorf("no proof: %q", proof)
		return
	}
	signature, _ := base64.RawURLEncoding.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, sum[:], signature); err != nil {
		t.Error(err)
	}
	var claims struct {
		Iat, Exp int64
		Iss      string
	}
	text, _ := base64.RawURLEncoding.DecodeString(parts[1])
	if err := json.Unmarshal(text, &claims); err != nil || claims.Iss != "7" || claims.Exp-claims.Iat > 600 || claims.Exp <= time.Now().Unix() {
		t.Errorf("%s %v", text, err)
	}
}

var readingCode = Permissions{"contents": "read", "metadata": "read"}

func TestTokenForOneRepositoryIsKept(t *testing.T) {
	s := start(t)
	first, isNew, err := s.app.Token(context.Background(), "a/b", readingCode)
	if err != nil || !isNew || first.Secret != "t1" {
		t.Fatal(first.Secret, isNew, err)
	}
	if s.bodies[0] != `{"permissions":{"contents":"read","metadata":"read"},"repositories":["b"]}` {
		t.Error(s.bodies[0])
	}
	if same, isNew, _ := s.app.Token(context.Background(), "A/B", readingCode); isNew || same.Secret != "t1" {
		t.Error("the token is not used again")
	}
	s.rights = `{"metadata": "read"}`
	if other, _, err := s.app.Token(context.Background(), "a/b", Permissions{"metadata": "read"}); err != nil || other.Secret != "t2" {
		t.Error("other rights need another token", err)
	}
	s.rights = `{"contents": "read"}`
	s.app.tokens["a/b "+`{"contents":"read","metadata":"read"}`] = Token{"old", time.Now().Add(4 * time.Minute)}
	if late, isNew, err := s.app.Token(context.Background(), "a/b", readingCode); err != nil || !isNew || late.Secret == "old" {
		t.Error("a token that soon ends is used", err)
	}
	if strings.Contains(fmt.Sprintf("%v %s", first, first), "t1") {
		t.Error("the secret can get into a log")
	}
}

func TestAnswersThatDoNotFit(t *testing.T) {
	later := time.Now().Add(time.Hour).Format(time.RFC3339)
	for name, text := range map[string]string{
		"more rights":   `{"token": "x", "expires_at": "` + later + `", "permissions": {"contents": "write"}}`,
		"other rights":  `{"token": "x", "expires_at": "` + later + `", "permissions": {"administration": "read"}}`,
		"has ended":     `{"token": "x", "expires_at": "2020-01-01T00:00:00Z"}`,
		"without end":   `{"token": "x"}`,
		"without token": `{"expires_at": "` + later + `"}`,
		"no JSON":       `<html>`,
	} {
		s := start(t)
		s.answer = func(w http.ResponseWriter, r *http.Request) bool {
			if strings.HasSuffix(r.URL.Path, "/access_tokens") {
				fmt.Fprint(w, text)
				return true
			}
			return false
		}
		if token, _, err := s.app.Token(context.Background(), "a/b", readingCode); err == nil {
			t.Errorf("%s: %q is accepted", name, token.Secret)
		}
	}
}

func TestErrors(t *testing.T) {
	for _, one := range []struct {
		status int
		header string
		text   string
		want   int
	}{
		{404, "", `{"message": "Not Found"}`, 404},
		{422, "", `{"message": "no right"}`, 422},
		{403, "", `{"message": "forbidden"}`, 403},
		{403, "Retry-After", `{}`, 429},
		{403, "", `{"message": "API rate limit exceeded"}`, 429},
		{302, "Location", ``, 302},
		{500, "", `<html>`, 500},
	} {
		s := start(t)
		s.answer = func(w http.ResponseWriter, _ *http.Request) bool {
			if one.header != "" {
				w.Header().Set(one.header, "/other")
			}
			w.WriteHeader(one.status)
			fmt.Fprint(w, one.text)
			return true
		}
		_, _, err := s.app.Token(context.Background(), "a/b", readingCode)
		of := (*Error)(nil)
		if !errors.As(err, &of) || of.Status != one.want {
			t.Errorf("%d: %v", one.status, err)
		}
		if len(s.asked) != 1 {
			t.Errorf("%d: %v", one.status, s.asked)
		}
	}
	s := start(t)
	s.Close()
	_, _, err := s.app.Token(context.Background(), "a/b", readingCode)
	if of := (*Error)(nil); !errors.As(err, &of) || of.Status != 0 {
		t.Error(err)
	}
	if _, _, err := s.app.Token(context.Background(), "a/../b", readingCode); err == nil {
		t.Error("a wrong name is accepted")
	}
}

func TestNameIsAskedOnce(t *testing.T) {
	s := start(t)
	for range 2 {
		if name, err := s.app.Name(context.Background()); name != "digger[bot]" || err != nil {
			t.Error(name, err)
		}
	}
	if len(s.asked) != 1 {
		t.Error(s.asked)
	}
}

func TestRepositoriesOfAllInstallations(t *testing.T) {
	s := start(t)
	s.rights = `{"metadata": "read"}`
	s.answer = func(w http.ResponseWriter, r *http.Request) bool {
		page := r.URL.Query().Get("page")
		switch r.URL.Path {
		case "/app/installations":
			fmt.Fprint(w, `[{"id": 1, "account": {"login": "a"}}, {"id": 2, "account": {"login": "a"}, "suspended_at": "2026-01-01T00:00:00Z"}, {"id": 3, "account": {"login": "c"}}]`)
		case "/installation/repositories":
			if r.Header.Get("Authorization") == "Bearer t2" {
				fmt.Fprint(w, `{"repositories": [{"id": 7, "full_name": "c/d", "default_branch": "trunk"}, {"full_name": "c/.."}]}`)
				return true
			}
			names := []string{}
			for i := range map[string]int{"1": 100, "2": 1}[page] {
				names = append(names, fmt.Sprintf(`{"full_name": "a/r%s-%d", "default_branch": "main"}`, page, i))
			}
			fmt.Fprintf(w, `{"repositories": [%s]}`, strings.Join(names, ","))
		default:
			return false
		}
		return true
	}
	all, err := s.app.Repositories(context.Background())
	found := all.Repositories
	if len(all.Failed)+len(all.Others) != 0 {
		t.Error(all.Failed, all.Others)
	}
	if err != nil || len(found) != 102 || found["c/d"] != (Installed{7, "trunk"}) || found["a/r2-0"].Branch != "main" {
		t.Error(len(found), err)
	}
	if len(s.bodies) != 2 || s.bodies[0] != `{"permissions":{"metadata":"read"}}` {
		t.Error(s.bodies)
	}
}

func TestKeys(t *testing.T) {
	_, short := newKey(t, 1024)
	key, good := newKey(t, 2048)
	other, _ := x509.MarshalPKCS8PrivateKey(key)
	curve, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	wrong, _ := x509.MarshalPKCS8PrivateKey(curve)
	pkcs8 := func(data []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: data}))
	}
	for _, text := range []string{good, pkcs8(other)} {
		if _, err := New("https://github.com", 7, text, []string{"a", "C"}); err != nil {
			t.Error(err)
		}
	}
	for name, text := range map[string]string{"short": short, "no PEM": "nonsense", "curve": pkcs8(wrong), "damaged": pkcs8([]byte("x"))} {
		if _, err := New("https://github.com", 7, text, []string{"a", "C"}); err == nil {
			t.Error(name, "is accepted")
		}
	}
	if app, _ := New("https://git.example.com", 7, good, nil); app.api != "https://git.example.com/api/v3" {
		t.Error(app.api)
	}
}

// Everybody can install a public app. Nothing of that may reach the service, cost many requests, or hide the accounts that count.
//
// @relation(REV-906, scope=function)
func TestStrangersWithTheApp(t *testing.T) {
	s := start(t)
	s.rights = `{"metadata": "read"}`
	var pages func(page string) string
	broken := ""
	s.answer = func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/app/installations":
			fmt.Fprint(w, pages(r.URL.Query().Get("page")))
		case "/installation/repositories":
			fmt.Fprint(w, `{"repositories": [{"id": 7, "full_name": "c/d", "default_branch": "trunk"}]}`)
		case broken:
			w.WriteHeader(500)
		default:
			return false
		}
		return true
	}
	strangers := func(number int) string { return strings.Repeat(`{"id": 9, "account": {"login": "evil"}},`, number) }
	pages = func(string) string {
		return `[` + strangers(20) + `{"id": 8}, {"id": 8, "account": {"login": "<b>"}}, {"id": 1, "account": {"login": "A"}}, {"id": 3, "account": {"login": "c"}}]`
	}
	found, err := s.app.Repositories(t.Context())
	if err != nil || len(found.Repositories) != 1 || len(found.Failed) != 0 || len(found.Others) != maxOthers || found.Others[0] != "evil" || len(s.bodies) != 2 {
		t.Error(found, err, s.bodies)
	}
	broken = "/app/installations/1/access_tokens"
	if found, err = s.app.Repositories(t.Context()); err != nil || fmt.Sprint(found.Failed) != "[A]" || found.Repositories["c/d"].Number != 7 {
		t.Error(found, err)
	}
	broken, s.asked = "", nil
	pages = func(page string) string {
		first := map[bool]string{true: `{"id": 3, "account": {"login": "c"}}`, false: `{"id": 9, "account": {"login": "evil"}}`}[page == "1"]
		return `[` + strangers(99) + first + `]`
	}
	if found, err = s.app.Repositories(t.Context()); err != nil || fmt.Sprint(found.Failed) != "[a]" || len(found.Repositories) != 1 || len(s.asked) != maxPages+2 {
		t.Error(found, err, len(s.asked))
	}
	s.asked = nil
	pages = func(string) string {
		return `[` + strangers(98) + `{"id": 3, "account": {"login": "c"}}, {"id": 1, "account": {"login": "a"}}]`
	}
	if found, err = s.app.Repositories(t.Context()); err != nil || len(found.Failed) != 0 || len(s.asked) != 5 {
		t.Error("it goes on although all accounts are found:", found, err, s.asked)
	}
}

// @relation(REV-906, scope=function)
func TestNoTokenForOtherAccounts(t *testing.T) {
	s := start(t)
	for _, name := range []string{"evil/b", "a-/b", "ac/b"} {
		_, _, err := s.app.Token(t.Context(), name, readingCode)
		_, other := s.app.Granted(t.Context(), name)
		if StatusOf(err) != 403 || StatusOf(other) != 403 || len(s.asked) != 0 {
			t.Error(name, err, other, s.asked)
		}
	}
	for account, status := range map[string]int{`{"login": "evil"}`: 403, `{}`: 0, `null`: 0} { // has moved, or is unclear
		s.answer = func(w http.ResponseWriter, r *http.Request) bool {
			if strings.HasSuffix(r.URL.Path, "/installation") {
				fmt.Fprintf(w, `{"id": 5, "account": %s}`, account)
				return true
			}
			return false
		}
		if token, _, err := s.app.Token(t.Context(), "a/b", readingCode); err == nil || StatusOf(err) != status || token.Secret != "" || len(s.bodies) != 0 {
			t.Error(account, err, s.bodies)
		}
	}
	s.app.accounts = nil
	if _, _, err := s.app.Token(t.Context(), "a/b", readingCode); err == nil {
		t.Error("without accounts, everybody is allowed")
	}
}

func TestMissingRightIsNotAskedForAgainAndAgain(t *testing.T) {
	s := start(t)
	now, refuses := time.Now(), true
	s.app.now = func() time.Time { return now }
	s.answer = func(w http.ResponseWriter, r *http.Request) bool {
		if refuses && strings.HasSuffix(r.URL.Path, "/access_tokens") {
			w.WriteHeader(422)
			fmt.Fprint(w, `{"message": "no right"}`)
			return true
		}
		return false
	}
	ask := func(requests int, repeated bool) {
		t.Helper()
		s.asked = nil
		_, _, err := s.app.Token(t.Context(), "A/b", readingCode)
		var before *Repeated
		if StatusOf(err) != 422 || errors.As(err, &before) != repeated || len(s.asked) != requests {
			t.Error(err, s.asked)
		}
	}
	ask(2, false)
	ask(0, true)
	now = now.Add(patience)
	ask(2, true)
	s.app.Forget("a/other")
	ask(0, true)
	s.app.Forget("a/B")
	ask(2, false)
	now, refuses = now.Add(patience), false
	if token, _, err := s.app.Token(t.Context(), "a/b", readingCode); err != nil || token.Secret == "" || len(s.app.refused) != 0 {
		t.Error(err, s.app.refused)
	}
}

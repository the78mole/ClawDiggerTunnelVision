package setup

// @relation(REV-019, scope=file)

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/broker"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/github"
)

type world struct {
	form   *Form
	here   *httptest.Server
	asked  []string
	answer map[string]any
	kind   string
}

func start(t *testing.T, kind string, closes bool, public ...bool) *world {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	w := &world{kind: kind, answer: map[string]any{"id": 7, "slug": "digger", "permissions": broker.Rights(closes), "webhook_secret": "x",
		"pem": string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))}}
	api := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		w.asked = append(w.asked, r.Method+" "+r.URL.Path)
		if r.URL.Path == "/users/Mole" {
			fmt.Fprintf(out, `{"type": %q}`, w.kind)
		} else if strings.HasSuffix(r.URL.Path, "/conversions") && w.answer != nil {
			out.WriteHeader(201)
			_ = json.NewEncoder(out).Encode(w.answer)
		} else {
			out.WriteHeader(404)
			fmt.Fprint(out, "SECRET")
		}
	}))
	t.Cleanup(api.Close)
	w.here = httptest.NewUnstartedServer(nil)
	self := "http://" + w.here.Listener.Addr().String()
	if w.form, err = New(context.Background(), "https://github.com", api.URL, "Mole", self, closes, len(public) > 0); err != nil {
		t.Fatal(err)
	}
	w.here.Config.Handler = w.form.Handler()
	w.here.Start()
	t.Cleanup(w.here.Close)
	return w
}

func (w *world) get(t *testing.T, path, host string) (*http.Response, string) {
	t.Helper()
	request, _ := http.NewRequest("GET", w.here.URL+path, nil)
	if host != "" {
		request.Host = host
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	answer, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer answer.Body.Close()
	text, _ := io.ReadAll(answer.Body)
	return answer, string(text)
}

func TestManifestHasTheRights(t *testing.T) {
	for closes, contents := range map[bool]string{false: "read", true: "write"} {
		w := start(t, "User", closes)
		text, _ := w.form.manifest()
		var found struct {
			Name        string
			RedirectURL string             `json:"redirect_url"`
			Permissions github.Permissions `json:"default_permissions"`
			Public      *bool
		}
		if err := json.Unmarshal([]byte(text), &found); err != nil {
			t.Fatal(err)
		}
		if found.Permissions["contents"] != contents || found.Permissions["pull_requests"] != "write" || len(found.Permissions) != 6 ||
			found.Public == nil || *found.Public || found.RedirectURL != w.here.URL+"/created" || found.Name != "clawdigger-mole" {
			t.Error(text)
		}
	}
}

// @relation(REV-906, scope=function)
func TestPublicOnlyForOtherAccounts(t *testing.T) {
	for _, public := range [][]bool{nil, {true}} {
		w := start(t, "User", false, public...)
		_, text := w.get(t, "/", "")
		if manifest, _ := w.form.manifest(); strings.Contains(manifest, `"public":true`) != (public != nil) || strings.Contains(text, "everybody can install it") != (public != nil) {
			t.Error(public, manifest, text)
		}
	}
}

func TestFormLeadsToTheOwner(t *testing.T) {
	for kind, action := range map[string]string{"User": "https://github.com/settings/apps/new?state=",
		"Organization": "https://github.com/organizations/Mole/settings/apps/new?state="} {
		w := start(t, kind, false)
		answer, text := w.get(t, "/", "")
		if answer.StatusCode != 200 || !strings.Contains(text, `action="`+action+w.form.state+`"`) || !strings.Contains(text, "&#34;contents&#34;:&#34;read&#34;") {
			t.Error(kind, text)
		}
		if !strings.Contains(answer.Header.Get("Content-Security-Policy"), "form-action https://github.com;") {
			t.Error(answer.Header)
		}
	}
}

func TestAppComesBack(t *testing.T) {
	w := start(t, "User", false)
	path := "/created?code=c0de&state=" + url.QueryEscape(w.form.state)
	answer, _ := w.get(t, path, "")
	if answer.StatusCode != 303 || answer.Header.Get("Location") != "https://github.com/apps/digger/installations/new" {
		t.Error(answer.Status, answer.Header)
	}
	if again, _ := w.get(t, path, ""); again.StatusCode != 409 {
		t.Error("a second app is taken over:", again.Status)
	}
	if app := <-w.form.Done(); app.ID != 7 || app.Slug != "digger" || !strings.Contains(app.Key, "PRIVATE KEY") {
		t.Error(app.ID, app.Slug)
	}
}

func TestForeignAnswersAreRefused(t *testing.T) {
	w := start(t, "User", false)
	good := url.QueryEscape(w.form.state)
	for _, path := range []string{"/created", "/created?code=c0de", "/created?code=c0de&state=x", "/created?code=c0de&state=" + good + "x",
		"/created?state=" + good, "/created?code=..%2F..%2Fuser&state=" + good} {
		if answer, _ := w.get(t, path, ""); answer.StatusCode != 403 {
			t.Error(path, answer.Status)
		}
	}
	for _, path := range []string{"/", "/created?code=c0de&state=" + good} {
		if answer, text := w.get(t, path, "evil.example.com"); answer.StatusCode != 403 || strings.Contains(text, w.form.state) {
			t.Error("another name:", answer.Status)
		}
	}
	if len(w.asked) != 1 {
		t.Error("GitHub was asked:", w.asked)
	}
}

func TestUnusableApps(t *testing.T) {
	for name, change := range map[string]func(*world){
		"refused":      func(w *world) { w.answer = nil },
		"no key":       func(w *world) { w.answer["pem"] = "x" },
		"no ID":        func(w *world) { w.answer["id"] = 0 },
		"strange name": func(w *world) { w.answer["slug"] = "../x" },
		"less rights":  func(w *world) { w.answer["permissions"] = github.Permissions{"metadata": "read"} },
	} {
		w := start(t, "User", false)
		change(w)
		answer, text := w.get(t, "/created?code=c0de&state="+url.QueryEscape(w.form.state), "")
		if answer.StatusCode != 502 || strings.Contains(text, "SECRET") || len(w.form.Done()) != 0 {
			t.Error(name, answer.Status, text)
		}
	}
	if _, err := New(context.Background(), "https://github.com", "http://127.0.0.1:1", "a/b", "", false, false); err == nil {
		t.Error("a wrong account is accepted")
	}
}

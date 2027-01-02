// Package setup creates the GitHub App of an installation with a few clicks. GitHub gets the list of rights as a
// manifest, so nobody has to choose them, and gives the key back directly:
// https://docs.github.com/apps/sharing-github-apps/registering-a-github-app-from-a-manifest
//
// It runs once, on the own computer, and ends after that.
//
// @relation(REV-019, scope=file)
package setup

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/broker"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/github"
)

const (
	homepage  = "https://github.com/the78mole/ClawDiggerTunnelVision"
	created   = "/created"
	maxAnswer = 1 << 20
	maxName   = 34 // characters, a limit of GitHub
)

// App is what GitHub gives back.
type App struct {
	ID   int64
	Slug string
	Key  string // PEM
}

// Form leads a person to GitHub and back.
type Form struct {
	url, api, owner, self string
	organization          bool
	closes, public        bool
	state                 string
	client                *http.Client
	done                  chan App
}

var (
	validOwner = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	validCode  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,200}$`)
	validSlug  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,99}$`)
)

// New prepares the form. url is the address of GitHub, self that of this form in the browser. With closes, the app
// may also close its conversations. Only a public one can be installed by other accounts than owner.
func New(ctx context.Context, url, api, owner, self string, closes, public bool) (*Form, error) {
	if !validOwner.MatchString(owner) {
		return nil, fmt.Errorf("%q is no account of GitHub", owner)
	}
	f := &Form{url: url, api: api, owner: owner, self: self, closes: closes, public: public, state: rand.Text(), done: make(chan App, 1),
		client: &http.Client{Timeout: 30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	var account struct{ Type string }
	if err := f.call(ctx, http.MethodGet, "/users/"+owner, &account); err != nil {
		return nil, fmt.Errorf("the account %s: %w", owner, err)
	}
	f.organization = account.Type == "Organization"
	return f, nil
}

// Done gives the app once it exists.
func (f *Form) Done() <-chan App { return f.done }

// Handler shows the form, and takes the answer of GitHub.
func (f *Form) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", f.show)
	mux.HandleFunc("GET "+created, f.finish)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Under another name, a web page of a stranger could read this one (DNS rebinding).
		if "http://"+r.Host != f.self {
			http.Error(w, "Unknown name.", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action "+f.url+"; base-uri 'none'; frame-ancestors 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

func (f *Form) manifest() (string, error) {
	name := "clawdigger-" + strings.ToLower(f.owner)
	text, err := json.Marshal(map[string]any{
		"name": name[:min(len(name), maxName)], "url": homepage, "redirect_url": f.self + created, "public": f.public,
		"description": "Reviews pull requests. Self-hosted.", "default_permissions": broker.Rights(f.closes), "default_events": []string{},
	})
	return string(text), err
}

var page = template.Must(template.New("").Parse(`<!DOCTYPE html><html lang="en"><meta charset="utf-8"><title>ClawDigger</title>
<style>body{font:1.1em/1.5 sans-serif;max-width:40em;margin:3em auto;padding:0 1em}button{font:inherit;padding:.6em 1.2em}</style>
<h1>Create the GitHub App</h1>
<p>GitHub asks for a name, and everything else is filled in. The app belongs to <b>{{.Owner}}</b> and gets these rights:</p>
<ul>{{range $name, $level := .Rights}}<li>{{$name}}: {{$level}}</li>{{end}}</ul>
{{if .Public}}<p>It is public, because it should also work for other accounts. So everybody can install it, but ClawDigger only works for
the accounts in your settings.</p>{{end}}
<p>After that, GitHub asks where to install it. Choose <b>Only select repositories</b>.</p>
<form action="{{.Action}}" method="post"><input type="hidden" name="manifest" value="{{.Manifest}}">
<button>Continue to GitHub</button></form></html>`))

func (f *Form) show(w http.ResponseWriter, _ *http.Request) {
	manifest, err := f.manifest()
	if err != nil {
		http.Error(w, "The form cannot be shown.", http.StatusInternalServerError)
		return
	}
	action := f.url + "/settings/apps/new?state=" + f.state
	if f.organization {
		action = f.url + "/organizations/" + f.owner + "/settings/apps/new?state=" + f.state
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = page.Execute(w, map[string]any{"Owner": f.owner, "Rights": broker.Rights(f.closes), "Action": action, "Manifest": manifest, "Public": f.public})
}

func (f *Form) finish(w http.ResponseWriter, r *http.Request) {
	state, code := r.URL.Query().Get("state"), r.URL.Query().Get("code")
	if subtle.ConstantTimeCompare([]byte(state), []byte(f.state)) != 1 || !validCode.MatchString(code) {
		http.Error(w, "This answer does not belong to the form. Please start again.", http.StatusForbidden)
		return
	}
	app, err := f.take(r.Context(), code)
	if err != nil {
		slog.Error("the app was not taken over", "error", err)
		http.Error(w, "GitHub did not give the app back. The terminal says why.", http.StatusBadGateway)
		return
	}
	select {
	case f.done <- app:
		http.Redirect(w, r, f.url+"/apps/"+app.Slug+"/installations/new", http.StatusSeeOther)
	default:
		http.Error(w, "There is an app already.", http.StatusConflict)
	}
}

// take changes the code, which works once, into the app.
func (f *Form) take(ctx context.Context, code string) (App, error) {
	var answer struct {
		ID          int64
		Slug        string
		PEM         string
		Permissions github.Permissions
	}
	if err := f.call(ctx, http.MethodPost, "/app-manifests/"+code+"/conversions", &answer); err != nil {
		return App{}, err
	}
	if answer.ID <= 0 || !validSlug.MatchString(answer.Slug) {
		return App{}, errors.New("GitHub gave no usable answer")
	}
	if _, err := github.New(f.url, answer.ID, answer.PEM, nil); err != nil {
		return App{}, err
	}
	for right, level := range broker.Rights(f.closes) {
		if answer.Permissions[right] != level {
			return App{}, fmt.Errorf("the app has not got the right %s: %s", right, level)
		}
	}
	return App{answer.ID, answer.Slug, answer.PEM}, nil
}

// call never puts an answer into an error, because it can contain the key.
func (f *Form) call(ctx context.Context, method, path string, answer any) error {
	request, err := http.NewRequestWithContext(ctx, method, f.api+path, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("User-Agent", "clawdigger")
	response, err := f.client.Do(request)
	if err != nil {
		return errors.New("GitHub does not answer")
	}
	defer response.Body.Close()
	if response.StatusCode/100 != 2 {
		return fmt.Errorf("GitHub answers %d", response.StatusCode)
	}
	if json.NewDecoder(io.LimitReader(response.Body, maxAnswer)).Decode(answer) != nil {
		return errors.New("the answer of GitHub is not readable")
	}
	return nil
}

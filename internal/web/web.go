// Package web is the web page: who may ask, and which page or change belongs to which address.
//
// It runs in a container of its own without keys and without the database. What it shows and everything that a person orders
// goes through the coordinator, which decides once more. Titles and findings contain text of strangers, so only templates that
// escape everything write them, and the page allows no scripts but its own files and no inline styles.
//
// @relation(REV-040, scope=file)
package web

import (
	"bytes"
	"embed"
	"errors"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/desk"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/rights"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/starter"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/version"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/view"
)

const (
	look = time.Second // between two looks for changes while a browser shows a page
	// After so long, the browser is told to look in any case: some things only change with the time, such as limits. Reverse
	// proxies also end connections that stay silent for a minute.
	atLeast     = 30 * time.Second
	patience    = time.Minute // for one answer
	maxForm     = 50_000      // a form can name many repositories
	themeCookie = "clawdigger-theme"
	year        = 365 * 24 * time.Hour
)

var headers = map[string]string{
	"Content-Security-Policy": "default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'self'; img-src 'self'; " +
		"base-uri 'none'; form-action 'self'; frame-ancestors 'none'",
	"X-Content-Type-Options": "nosniff",
	// With "no-referrer", browsers would hide that a form is from this page.
	"Referrer-Policy": "same-origin",
	"Cache-Control":   "no-store",
}

//go:embed files
var files embed.FS

type site struct {
	settings config.Settings
	desk     *Desk
	ways     *signIn
	stars    *news
	newest   *news
	now      func() time.Time
}

// New web page. client asks GitHub, nil: nobody asks for the stars and the newest release.
func New(settings config.Settings, client *http.Client, now func() time.Time) (http.Handler, error) {
	asked := client
	if asked == nil {
		asked = http.DefaultClient
	}
	s := &site{settings: settings, desk: NewDesk(filepath.Join(settings.Desk, "web", "desk.sock")), stars: newStars(client), newest: newNewest(client), now: now}
	var err error
	if s.ways, err = newSignIn(settings, s.desk, asked, now); err != nil {
		return nil, err
	}
	if !s.ways.isNeeded() {
		if !settings.OpenToEveryone {
			return nil, errors.New("web.sign_in is missing in the settings. Without it, everybody who reaches the web page could use it. " +
				"If you want that, set web.open_to_everyone")
		}
		slog.Warn("the web page has no sign-in: everybody who reaches it can use it, see web.sign_in")
	}
	mux := http.NewServeMux()
	for _, name := range []string{"web.css", "web.js", "copy.js", "logo.png"} {
		mux.HandleFunc("GET /"+name, func(w http.ResponseWriter, r *http.Request) {
			if name == "logo.png" {
				w.Header().Set("Cache-Control", "max-age=86400")
			}
			http.ServeFileFS(w, r, files, "files/"+name)
		})
	}
	s.signInPages(mux)
	// Also decides about unknown addresses, so that nobody learns without a session which ones exist.
	mux.Handle("/", s.inside())
	return s.door(mux), nil
}

// KnownHost says whether the name in the address is one of this service. Another one would let a web page of a stranger read
// this one (DNS rebinding).
//
// @relation(REV-050, scope=function)
func KnownHost(header string, names []string) bool {
	host := header
	if name, _, err := net.SplitHostPort(header); err == nil {
		host = name
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	return host == "localhost" || slices.Contains(names, host)
}

// door refuses requests under other names and forms of other web pages, and gives every answer the same headers.
//
// @relation(REV-050, scope=function)
func (s *site) door(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for name, value := range headers {
			w.Header().Set(name, value)
		}
		if r.URL.Path != "/events" {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(patience))
		}
		if !KnownHost(r.Host, s.settings.WebNames) {
			plain(w, http.StatusForbidden, "Unknown name. Add it to web.names in clawdigger.yml, or use the IP address.")
			return
		}
		// Browsers name the page that a form is from. Without this, any web page could send one.
		if _, origin, _ := strings.Cut(r.Header.Get("Origin"), "://"); r.Method == http.MethodPost && !strings.EqualFold(origin, r.Host) {
			plain(w, http.StatusForbidden, "This form is not from this page.")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodPost {
			plain(w, http.StatusMethodNotAllowed, "This is not possible here.")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxForm)
		next.ServeHTTP(w, r)
	})
}

func plain(w http.ResponseWriter, status int, text string) { http.Error(w, text, status) }

func goTo(w http.ResponseWriter, r *http.Request, where string) {
	http.Redirect(w, r, where, http.StatusSeeOther)
}

// fields of a form, empty if it is too large or broken. That fits to no form.
func fields(r *http.Request) url.Values {
	if r.ParseForm() != nil {
		return url.Values{}
	}
	return r.PostForm
}

// isEncrypted tells how the browser reaches the page, also behind a reverse proxy. It says so itself in a form.
func isEncrypted(r *http.Request) bool {
	return strings.HasPrefix(strings.ToLower(r.Header.Get("Origin")), "https://")
}

// frameFor a request.
func (s *site) frameFor(r *http.Request, who rights.Creator) *frame {
	f := &frame{Language: "en", Theme: themes[0].Value, Person: who.Name, Inside: true, Live: true, Version: version.Number, Newest: s.newest.get(), Stars: -1,
		URL: s.settings.URL, File: config.Files[0], WholeStart: s.settings.WholeStart, now: s.now()}
	f.IsNewer = isNewer(f.Newest, f.Version)
	if isGerman(r.Header.Get("Accept-Language")) {
		f.Language = "de"
	}
	if count, err := strconv.Atoi(s.stars.get()); err == nil {
		f.Stars = count
	}
	// What the browser sends can be anything, so the page only takes one of its own words.
	if cookie, err := r.Cookie(themeCookie); err == nil && slices.ContainsFunc(themes, func(one theme) bool { return one.Value == cookie.Value }) {
		f.Theme = cookie.Value
	}
	return f
}

// show a page that is built by a template.
func (s *site) show(w http.ResponseWriter, r *http.Request, status int, f *frame, name string, data any) {
	var body, whole bytes.Buffer
	err := all.ExecuteTemplate(&body, name, f.With(data))
	if err == nil {
		f.Body = template.HTML(body.String()) //nolint:gosec // written by a template
		err = all.ExecuteTemplate(&whole, "page", f)
	}
	if err != nil {
		slog.Error("a page failed", "path", r.URL.Path, "error", err)
		plain(w, http.StatusInternalServerError, "This page failed. See the log.")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(whole.Bytes())
}

// signInPages are for people without a session.
func (s *site) signInPages(mux *http.ServeMux) {
	form := func(w http.ResponseWriter, r *http.Request, err error) {
		f, status := s.frameFor(r, rights.Creator{}), http.StatusOK
		f.Inside, f.Live, f.Title = false, false, f.Plain("Sign in")
		content := struct {
			Error    *signInError
			Password bool
			GitHub   string
		}{Password: s.ways.password != nil}
		if s.ways.github != nil {
			// With the whole address, because GitHub sends the browser back there, and cookies belong to one name.
			content.GitHub = s.settings.WebAddress + startPath
		}
		if err != nil && !errors.As(err, &content.Error) {
			s.failed(w, r, err)
			return
		} else if err != nil {
			status = http.StatusForbidden
		}
		s.show(w, r, status, f, "sign-in", content)
	}
	begin := func(w http.ResponseWriter, r *http.Request, token string, encrypted bool) {
		keep(w, sessionCookie, token, lifetime, encrypted)
		goTo(w, r, "/")
	}
	mux.HandleFunc("GET /sign-in", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.ways.of(r); ok {
			goTo(w, r, "/")
			return
		}
		form(w, r, nil)
	})
	if s.ways.password != nil {
		mux.HandleFunc("POST /sign-in", func(w http.ResponseWriter, r *http.Request) {
			given := fields(r)
			token, err := s.ways.byPassword(given.Get("name"), given.Get("password"))
			if err != nil {
				form(w, r, err)
				return
			}
			begin(w, r, token, isEncrypted(r))
		})
	}
	if s.ways.github == nil {
		return
	}
	encrypted := strings.HasPrefix(s.settings.WebAddress, "https://")
	mux.HandleFunc("GET "+startPath, func(w http.ResponseWriter, r *http.Request) {
		address, started := s.ways.github.start()
		keep(w, startedCookie, started, startedLifetime, encrypted)
		goTo(w, r, address)
	})
	mux.HandleFunc("GET "+callbackPath, func(w http.ResponseWriter, r *http.Request) {
		started := ""
		if cookie, err := r.Cookie(startedCookie); err == nil {
			started = cookie.Value
		}
		who, err := s.ways.github.finish(r.Context(), started, r.URL.Query().Get("state"), r.URL.Query().Get("code"))
		if err != nil {
			form(w, r, err)
			return
		}
		begin(w, r, s.ways.begin(who), encrypted)
	})
}

// failed answers what did not work.
func (s *site) failed(w http.ResponseWriter, r *http.Request, err error) {
	var refused *refusal
	switch {
	case r.Context().Err() != nil: // nobody waits any more
	case errors.Is(err, errMissing):
		s.missing(w, r)
	case errors.As(err, &refused):
		plain(w, refused.status, refused.text)
	default:
		slog.Error("the web page gets no answer", "path", r.URL.Path, "error", err)
		plain(w, http.StatusServiceUnavailable, "The coordinator of the service does not answer. See the log.")
	}
}

// missing is the answer for an address without a page.
func (s *site) missing(w http.ResponseWriter, r *http.Request) {
	who, _ := s.ways.of(r)
	f := s.frameFor(r, who)
	if menu, err := read[view.Menu](r.Context(), s.desk, "/v1/pages/menu"); err == nil {
		f.Menu = *menu
	}
	f.Title = f.Plain("This page does not exist.")
	s.show(w, r, http.StatusNotFound, f, "missing", nil)
}

type handler func(w http.ResponseWriter, r *http.Request, who rights.Creator) error

// inside has all addresses for people who may use the page.
func (s *site) inside() http.Handler {
	mux := http.NewServeMux()
	for path, one := range map[string]handler{
		"GET /{$}": s.overview, "GET /repositories": s.repositories, "GET /repositories/{owner}/{name}": s.repository, "GET /consumption": s.consumption,
		"GET /jobs/{id}": s.job, "GET /tokens": s.tokens, "GET /tokens/{id}": s.token, "GET /events": s.events,
		"POST /sign-out": s.signOut, "POST /theme": s.changeTheme, "POST /repositories": s.search, "POST /repositories/{owner}/{name}": s.order,
		"POST /jobs/{id}": s.start, "POST /tokens": s.createToken, "POST /tokens/{id}": s.changeToken,
		"/": func(http.ResponseWriter, *http.Request, rights.Creator) error { return errMissing },
	} {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			who, ok := s.ways.of(r)
			if !ok {
				goTo(w, r, "/sign-in")
				return
			}
			if err := one(w, r, who); err != nil {
				s.failed(w, r, err)
			}
		})
	}
	return mux
}

var digits = regexp.MustCompile(`^[0-9]{1,15}$`)

// before is the value for an older page of a list, as a part of the address.
func before(r *http.Request) string {
	if value := r.URL.Query().Get("before"); digits.MatchString(value) && strings.Trim(value, "0") != "" {
		return "?before=" + value
	}
	return ""
}

func (s *site) overview(w http.ResponseWriter, r *http.Request, who rights.Creator) error {
	older := before(r)
	data, err := read[view.Overview](r.Context(), s.desk, "/v1/pages/overview"+older)
	if err != nil {
		return err
	}
	f := s.frameFor(r, who)
	f.Tab, f.Menu, f.Title = "/", data.Menu, f.Plain("Overview")
	if older != "" {
		f.Title = f.Plain("Older reviews")
		s.show(w, r, http.StatusOK, f, "older", data.Reviews)
		return nil
	}
	f.Refresh = 60
	s.show(w, r, http.StatusOK, f, "overview", f.overview(data))
	return nil
}

func (s *site) repositories(w http.ResponseWriter, r *http.Request, who rights.Creator) error {
	data, err := read[view.Repositories](r.Context(), s.desk, "/v1/pages/repositories")
	if err != nil {
		return err
	}
	f := s.frameFor(r, who)
	f.Tab, f.Menu, f.Title = "/repositories", data.Menu, f.Plain("Repositories")
	s.show(w, r, http.StatusOK, f, "repositories", data)
	return nil
}

// repository page.
//
// @relation(REV-048, scope=function)
func (s *site) repository(w http.ResponseWriter, r *http.Request, who rights.Creator) error {
	older := before(r)
	data, err := read[view.RepositoryPage](r.Context(), s.desk, "/v1/pages/repositories"+inPath(r.PathValue("owner"), r.PathValue("name"))+older)
	if err != nil {
		return err
	}
	f := s.frameFor(r, who)
	f.Tab, f.Menu, f.Title = "/repositories", data.Menu, data.Repository.Name
	// In a browser without scripts, only loading it again can show what the service has done. An offer changes nothing by itself,
	// and loading it again would undo what somebody is just choosing.
	if older == "" && data.Open != nil && data.Open.State != "offered" {
		if f.Refresh = 60; data.Open.Whole.IsCounting {
			f.Refresh = 5
		}
	}
	s.show(w, r, http.StatusOK, f, "repository", repositoryContent{data, data.Repository, older != ""})
	return nil
}

func (s *site) consumption(w http.ResponseWriter, r *http.Request, who rights.Creator) error {
	data, err := read[view.Cost](r.Context(), s.desk, "/v1/pages/cost")
	if err != nil {
		return err
	}
	f := s.frameFor(r, who)
	f.Tab, f.Menu, f.Title = "/consumption", data.Menu, f.Plain("Cost")
	s.show(w, r, http.StatusOK, f, "cost", f.cost(data, r.URL.Query().Get("by") == "model"))
	return nil
}

func (s *site) job(w http.ResponseWriter, r *http.Request, who rights.Creator) error {
	if !digits.MatchString(r.PathValue("id")) {
		return errMissing
	}
	data, err := read[view.JobPage](r.Context(), s.desk, "/v1/pages/jobs/"+r.PathValue("id"))
	if err != nil {
		return err
	}
	f := s.frameFor(r, who)
	content, err := f.job(data, r.URL.Query().Get("show"))
	if err != nil {
		return err
	}
	if f.Tab, f.Menu, f.Title = "/", data.Menu, content.Name; !data.HasReview && slices.Contains([]string{"waiting", "running", "batch"}, data.Job.State) {
		f.Refresh = 60
	}
	s.show(w, r, http.StatusOK, f, "job", content)
	return nil
}

// events say when something may have changed, and nothing about what. The browser then fetches the page.
//
// @relation(REV-092, scope=function)
func (s *site) events(w http.ResponseWriter, r *http.Request, _ rights.Creator) error {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no") // nginx would otherwise keep the messages back
	connection := http.NewResponseController(w)
	told, at := "-", time.Time{}
	for {
		if _, ok := s.ways.of(r); !ok {
			return nil
		}
		if state := s.desk.State(r.Context()); state != told || time.Since(at) >= atLeast {
			told, at = state, time.Now()
			_ = connection.SetWriteDeadline(at.Add(patience))
			if _, err := w.Write([]byte("data: changed\n\n")); err != nil {
				return nil //nolint:nilerr // the browser is gone
			}
			if err := connection.Flush(); err != nil {
				return nil //nolint:nilerr // the same
			}
		}
		select {
		case <-r.Context().Done():
			return nil
		case <-time.After(look):
		}
	}
}

// Changes ---------------------------------------------------------------------------------------------------------------------

func (s *site) signOut(w http.ResponseWriter, r *http.Request, _ rights.Creator) error {
	s.ways.end(r)
	goTo(w, r, "/")
	return nil
}

func unknown(w http.ResponseWriter) error {
	plain(w, http.StatusBadRequest, "Unknown action.")
	return nil
}

var ownPath = regexp.MustCompile(`^/([!-.0-\[\]-~][!-\[\]-~]*)?$`)

// changeTheme is kept only in the browser, and only as one of three words.
//
// @relation(REV-952, scope=function)
func (s *site) changeTheme(w http.ResponseWriter, r *http.Request, _ rights.Creator) error {
	given := fields(r)
	chosen := given.Get("theme")
	if len(given) != 1 || len(given["theme"]) != 1 || !slices.ContainsFunc(themes, func(one theme) bool { return one.Value == chosen }) {
		return unknown(w)
	}
	keep(w, themeCookie, chosen, year, isEncrypted(r))
	// Back to the page that the form is from, or the first one. Only its path counts, and never one that leads to another site.
	where := "/"
	if from, err := url.Parse(r.Header.Get("Referer")); err == nil {
		path := from.EscapedPath()
		if from.RawQuery != "" {
			path += "?" + from.RawQuery
		}
		if ownPath.MatchString(path) {
			where = path
		}
	}
	goTo(w, r, where)
	return nil
}

// @relation(REV-085, scope=function)
func (s *site) search(w http.ResponseWriter, r *http.Request, who rights.Creator) error {
	if given := fields(r); len(given) != 1 || given.Get("action") != "search" {
		return unknown(w)
	}
	// Without an answer of GitHub, the page says why.
	if err := s.desk.order(r.Context(), who, desk.Order{Name: "search"}); err != nil {
		slog.Warn("the list of repositories", "error", err)
	}
	goTo(w, r, "/repositories")
	return nil
}

// order activates or pauses a repository or ends that, or orders something for the review of all of it.
//
// @relation(REV-049, REV-052, REV-086, scope=function)
func (s *site) order(w http.ResponseWriter, r *http.Request, who rights.Creator) error {
	name := r.PathValue("owner") + "/" + r.PathValue("name")
	what, ok := orderOf(fields(r), name, s.now())
	if !ok {
		return unknown(w)
	}
	if err := s.desk.order(r.Context(), who, what); err != nil {
		return err
	}
	goTo(w, r, addressOf(name))
	return nil
}

var (
	aboutWhole = regexp.MustCompile(`^(start|later|stop|abort)-([0-9]{1,15})$`)
	clockTime  = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
	simple     = map[string]desk.Order{"pause": {Name: "pause"}, "end": {Name: "resume"}, "standard": {Name: "estimate"}, "deep": {Name: "estimate", Deep: true},
		"continue": {Name: "continue"}, "activate": {Name: "activate"}, "quiet": {Name: "activate", Quiet: true}, "deactivate": {Name: "deactivate"}}
)

// orderOf is what a form of a repository asks for. false: it is not one of these forms.
//
// @relation(REV-073, REV-074, REV-075, scope=function)
func orderOf(given url.Values, repository string, now time.Time) (desk.Order, bool) {
	for name, values := range given {
		if len(values) != 1 || !slices.Contains([]string{"action", "batch", "at", "by", "most"}, name) {
			return desk.Order{}, false
		}
	}
	if what, known := simple[given.Get("action")]; known {
		what.Repository = repository
		return what, len(given) == 1
	}
	parts := aboutWhole.FindStringSubmatch(given.Get("action"))
	if parts == nil {
		return desk.Order{}, false
	}
	number, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return desk.Order{}, false
	}
	if parts[1] == "stop" || parts[1] == "abort" {
		return desk.Order{Name: "stop", Number: number, AtOnce: parts[1] == "abort"}, true
	}
	what, start := desk.Order{Name: "start", Number: number, Batch: given.Get("batch") == "on", MaxDollars: jsonNumber(given.Get("most"))}, now
	for _, name := range []string{"at", "by"} {
		if value := given.Get(name); value != "" && !clockTime.MatchString(value) {
			return desk.Order{}, false
		}
	}
	if parts[1] == "later" {
		if given.Get("at") == "" {
			return desk.Order{}, false
		}
		start = next(given.Get("at"), now)
		what.StartAt = start.Unix()
	}
	if by := given.Get("by"); what.Batch && by != "" { // without the check mark, the page does not show this time
		what.FinishBy = next(by, start).Unix()
	}
	return what, true
}

// next time that it is so late, in the time zone of the page.
func next(clock string, now time.Time) time.Time {
	now = now.Local()
	hour, _ := strconv.Atoi(clock[:2])
	minute, _ := strconv.Atoi(clock[3:])
	at := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, time.Local)
	if !at.After(now) {
		at = time.Date(now.Year(), now.Month(), now.Day()+1, hour, minute, 0, 0, time.Local)
	}
	return at
}

// start a review that waits.
//
// @relation(REV-072, scope=function)
func (s *site) start(w http.ResponseWriter, r *http.Request, who rights.Creator) error {
	number, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return errMissing
	}
	if given := fields(r); len(given) != 1 || given.Get("action") != "start" {
		return unknown(w)
	}
	if err := s.desk.order(r.Context(), who, desk.Order{Name: "start", Number: number}); err != nil {
		return err
	}
	goTo(w, r, "/") // the queue, because a new job may replace this one
	return nil
}

// Starter is the page of the platform on which a person can create the settings file.
func (f *frame) Starter(repository, branch string) string {
	if branch == "" {
		branch = "HEAD"
	}
	return f.URL + inPath(strings.Split(repository, "/")...) + "/new/" + strings.ReplaceAll(url.PathEscape(branch), "%2F", "/") + "?" +
		url.Values{"filename": {f.File}, "value": {starter.Text}}.Encode()
}

// StarterText is its content.
func (f *frame) StarterText() string { return starter.Text }

var germanWeight = regexp.MustCompile(`^q=([01](?:\.[0-9]{0,3})?)$`)

// isGerman says whether the browser wants German before English.
func isGerman(header string) bool {
	german, english := 0.0, 0.0
	first := "" // of two with the same weight, the first one wins
	for part := range strings.SplitSeq(strings.ToLower(header), ",") {
		name, weight, _ := strings.Cut(strings.TrimSpace(part), ";")
		value := 1.0
		if match := germanWeight.FindStringSubmatch(strings.Join(strings.Fields(weight), "")); match != nil {
			value, _ = strconv.ParseFloat(match[1], 64)
		}
		name, _, _ = strings.Cut(strings.ReplaceAll(strings.TrimSpace(name), "_", "-"), "-")
		if (name == "de" || name == "en") && value > 0 && first == "" {
			first = name
		}
		switch name {
		case "de":
			german = max(german, value)
		case "en":
			english = max(english, value)
		}
	}
	return german > english || german == english && german > 0 && first == "de"
}

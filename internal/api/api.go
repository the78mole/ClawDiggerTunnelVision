// Package api answers programs (REST, under /api/v1) and language models (MCP, under /mcp).
//
// It runs in a container of its own without keys and without the database. Every request needs an access token, except for the
// description of the API and the page for trying it out. This package only passes questions on with that token. What it gets to
// see, and whether something is done, is decided by the coordinator.
//
// @relation(REV-094, scope=file)
package api

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/desk"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/view"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/web"
)

const (
	prefix      = "/api/v1"
	description = prefix + "/openapi.json"
	docs        = prefix + "/docs"
	perMinute   = 60 // requests of one token
	maxBody     = 100_000
	maxAnswer   = 64 << 20
	// For so long, an answer waits for an estimate, which a worker makes.
	patience = 12 * time.Second
	look     = 250 * time.Millisecond
)

//go:embed files
var files embed.FS

// Server of the API.
type server struct {
	settings config.Settings
	client   *http.Client
	now      func() time.Time
	mutex    sync.Mutex
	times    map[string][]time.Time // of the last requests, by the ID of the token
	tools    []tool
}

// New API. swagger is the folder with the files of Swagger UI. Without them, there is no page for trying it out.
func New(settings config.Settings, swagger string, now func() time.Time) (http.Handler, error) {
	socket := filepath.Join(settings.Desk, "api", "desk.sock")
	s := &server{settings: settings, now: now, times: map[string][]time.Time{}, client: &http.Client{Timeout: 5 * time.Minute, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}}}}
	var err error
	if s.tools, err = readTools(); err != nil {
		return nil, err
	}
	if settings.GitHubSignIn == nil && settings.Password == nil {
		slog.Warn("without web.sign_in there are no access tokens, so this refuses every request")
	}
	inside := http.NewServeMux()
	s.reads(inside)
	s.changes(inside)
	inside.HandleFunc("/mcp", s.mcp)
	inside.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		refuse(w, http.StatusNotFound, "There is nothing at this address.")
	})
	open, err := openPages(swagger)
	return s.guard(inside, open), err
}

// openPages contain no data, so everybody may ask for them. They load nothing from foreign servers.
//
// @relation(REV-097, scope=function)
func openPages(swagger string) (map[string]page, error) {
	about, err := files.ReadFile("files/openapi.json")
	if err != nil {
		return nil, err
	}
	open := map[string]page{description: {"application/json", about}}
	style, missing := os.ReadFile(filepath.Join(swagger, "swagger-ui.css"))
	script, alsoMissing := os.ReadFile(filepath.Join(swagger, "swagger-ui-bundle.js"))
	if missing != nil || alsoMissing != nil {
		return open, nil //nolint:nilerr // described above
	}
	start, err := files.ReadFile("files/swagger.js")
	open[docs] = page{"text/html; charset=utf-8", []byte(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>API - ClawDigger</title><link rel="stylesheet" href="docs/swagger-ui.css">
<script src="docs/swagger-ui-bundle.js" defer></script><script src="docs/swagger.js" defer></script></head>
<body><div id="page"></div></body></html>
`)}
	open[docs+"/swagger-ui.css"] = page{"text/css", style}
	open[docs+"/swagger-ui-bundle.js"] = page{"text/javascript", script}
	open[docs+"/swagger.js"] = page{"text/javascript", start}
	return open, err
}

type page struct {
	kind string
	data []byte
}

func refuse(w http.ResponseWriter, status int, text string) {
	write(w, status, map[string]string{"detail": text})
}

func write(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// holder of the token of a request.
type holder struct {
	ID, API, MCP string
	secret       string
	way          string
}

type key struct{}

func of(r *http.Request) holder {
	who, _ := r.Context().Value(key{}).(holder)
	return who
}

// guard lets only requests with a valid access token through.
func (s *server) guard(next http.Handler, open map[string]page) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Minute))
		if !s.isOwn(r) {
			refuse(w, http.StatusForbidden, "Unknown name. Add it to api.names in clawdigger.yml, or use the IP address.")
			return
		}
		if found, known := open[r.URL.Path]; known && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'self' 'unsafe-inline'; "+
				"img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("Content-Type", found.kind)
			_, _ = w.Write(found.data)
			return
		}
		who, ok := s.enter(w, r)
		if !ok {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), key{}, who)))
	})
}

// isOwn: no web page of a stranger may use the API through the browser of a person.
//
// @relation(REV-131, scope=function)
func (s *server) isOwn(r *http.Request) bool {
	if !web.KnownHost(r.Host, s.settings.APINames) {
		return false
	}
	values, sent := r.Header["Origin"]
	if !sent {
		return true
	}
	origin, err := url.Parse(strings.Join(values, ","))
	return err == nil && origin.Host != "" && strings.EqualFold(origin.Host, r.Host)
}

// enter checks the token. Otherwise it has answered why there is no answer.
//
// @relation(REV-095, REV-130, scope=function)
func (s *server) enter(w http.ResponseWriter, r *http.Request) (who holder, ok bool) {
	if strings.HasPrefix(r.URL.Path, "/.well-known/") {
		refuse(w, http.StatusNotFound, "There is no sign-in here. Use an access token from the web page.")
		return who, false
	}
	scheme, secret, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	who.secret, who.way = strings.TrimSpace(secret), "mcp" // whatever is not clearly the API counts as the MCP server
	if strings.HasPrefix(r.URL.Path, prefix+"/") {
		who.way = "api"
	}
	status := http.StatusUnauthorized
	if strings.EqualFold(scheme, "bearer") && who.secret != "" {
		var err error
		if status, err = s.ask(r.Context(), who, http.MethodGet, "/v1/token", nil, &who); err != nil {
			s.failed(w, r, err)
			return who, false
		}
	}
	level, what := who.API, "API"
	if who.way == "mcp" {
		level, what = who.MCP, "MCP server"
	}
	switch wait := 0; {
	case status != http.StatusOK || who.ID == "":
		w.Header().Set("WWW-Authenticate", "Bearer") // RFC 6750, section 3
		refuse(w, http.StatusUnauthorized, "An access token from the web page is needed: Authorization: Bearer clawdigger_...")
	case level != "read" && level != "write":
		refuse(w, http.StatusForbidden, "This access token is not for the "+what+". Its owner can change that on the web page.")
	default:
		if wait = s.wait(who.ID); wait == 0 {
			return who, true
		}
		w.Header().Set("Retry-After", strconv.Itoa(wait))
		refuse(w, http.StatusTooManyRequests, fmt.Sprintf("More than %d requests in a minute.", perMinute))
	}
	return who, false
}

// wait is how many seconds until this token may ask again, 0: now.
//
// @relation(REV-131, scope=function)
func (s *server) wait(id string) int {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	now := s.now()
	for one, times := range s.times {
		for len(times) > 0 && !times[0].After(now.Add(-time.Minute)) {
			times = times[1:]
		}
		if s.times[one] = times; len(times) == 0 {
			delete(s.times, one)
		}
	}
	times := s.times[id]
	if len(times) >= perMinute {
		return max(1, int(math.Ceil(times[0].Add(time.Minute).Sub(now).Seconds())))
	}
	s.times[id] = append(times, now)
	return 0
}

// refusal of the coordinator for the one who asks.
type refusal struct {
	status int
	text   string
}

func (r *refusal) Error() string { return r.text }

// ask the coordinator with the token of the request. The status is that of its answer, and only 200 fills the answer.
func (s *server) ask(ctx context.Context, who holder, method, path string, question, answer any) (status int, err error) {
	var body io.Reader
	if question != nil {
		data, err := json.Marshal(question)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, "http://desk"+path, body)
	if err != nil {
		return 0, err
	}
	request.Header.Set("Authorization", "Bearer "+who.secret)
	response, err := s.client.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxAnswer))
	if err != nil {
		return 0, err
	}
	if response.StatusCode == http.StatusOK {
		return response.StatusCode, json.Unmarshal(data, answer)
	}
	var refused struct{ Error string }
	if response.StatusCode == http.StatusForbidden && json.Unmarshal(data, &refused) == nil && refused.Error != "" {
		return 0, &refusal{response.StatusCode, refused.Error} // it is for the one who asks
	}
	if response.StatusCode >= http.StatusInternalServerError {
		return 0, fmt.Errorf("the coordinator answers %d: %.200s", response.StatusCode, data)
	}
	return response.StatusCode, nil
}

// question for something to read. The answer is the one of the coordinator, as it is.
func (s *server) question(ctx context.Context, path string, values url.Values) (json.RawMessage, error) {
	who, _ := ctx.Value(key{}).(holder)
	if values == nil {
		values = url.Values{}
	}
	values.Set("way", who.way)
	var found json.RawMessage
	status, err := s.ask(ctx, who, http.MethodGet, path+"?"+values.Encode(), nil, &found)
	var refused *refusal
	switch {
	case errors.As(err, &refused): // only if the question is not possible
		return nil, &refusal{http.StatusUnprocessableEntity, refused.text}
	case err != nil:
		return nil, err
	case status == http.StatusNotFound:
		return nil, &refusal{status, view.Missing}
	case status != http.StatusOK:
		return nil, &refusal{http.StatusUnprocessableEntity, "This question is not possible."}
	}
	return found, nil
}

// order something, and say what has become of it. An estimate needs a worker, so this waits for it for a while.
//
// @relation(REV-132, scope=function)
func (s *server) order(ctx context.Context, what desk.Order) (*view.ActionState, error) {
	who, _ := ctx.Value(key{}).(holder)
	var found action
	status, err := s.ask(ctx, who, http.MethodPost, "/v1/actions", struct {
		Way string `json:"way"`
		desk.Order
	}{who.way, what}, &found)
	switch {
	case err != nil:
		return nil, err
	case status == http.StatusNotFound || found.State == "refused" && found.Answer == view.Missing:
		return nil, &refusal{http.StatusNotFound, view.Missing}
	case status != http.StatusOK:
		return nil, &refusal{http.StatusUnprocessableEntity, "This order is not possible."}
	}
	state := found.shown()
	if what.Name == "estimate" && state.State == "done" {
		if text := s.estimate(ctx, found.Job); text != "" {
			state.Answer = text
		}
	}
	return state, nil
}

func (s *server) estimate(ctx context.Context, job int64) string {
	for until := time.Now().Add(patience); time.Now().Before(until); {
		found, err := s.question(ctx, "/v1/repositories", nil)
		var all []view.RepositoryState
		if err != nil || json.Unmarshal(found, &all) != nil {
			return ""
		}
		for _, one := range all {
			if one.FullReview != nil && one.FullReview.ID == job && one.FullReview.State == "offered" {
				return fmt.Sprintf("The review will probably cost %.2f $, or %.2f $ with the Batch API. It has not started.", one.FullReview.Estimate, one.FullReview.Estimate/2)
			}
		}
		select {
		case <-ctx.Done():
			return ""
		case <-time.After(look):
		}
	}
	return ""
}

func (s *server) failed(w http.ResponseWriter, r *http.Request, err error) {
	var refused *refusal
	if errors.As(err, &refused) {
		refuse(w, refused.status, refused.text)
		return
	}
	if r.Context().Err() == nil {
		slog.Error("the coordinator gives no answer", "path", r.URL.Path, "error", err)
	}
	refuse(w, http.StatusServiceUnavailable, "The coordinator of the service does not answer. See the log.")
}

// reads are the addresses that change nothing.
func (s *server) reads(mux *http.ServeMux) {
	for path, allowed := range map[string][]string{"/status": nil, "/repositories": nil, "/reviews": {"repository", "pull_request", "before", "limit"}, "/usage": {"days"},
		"/reviews/{id}": nil, "/actions/{id}": nil} {
		mux.HandleFunc("GET "+prefix+path, func(w http.ResponseWriter, r *http.Request) {
			values := url.Values{}
			for _, name := range allowed {
				if value := r.URL.Query().Get(name); value != "" {
					values.Set(name, value)
				}
			}
			found, err := s.question(r.Context(), "/v1"+strings.ReplaceAll(path, "{id}", url.PathEscape(r.PathValue("id"))), values)
			if err == nil && strings.HasPrefix(path, "/actions/") {
				found, err = asState(found)
			}
			if err != nil {
				s.failed(w, r, err)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(found)
		})
	}
}

// action as the coordinator tells it.
type action struct {
	ID, State, Answer string
	Job               int64 // 0: there is none
}

func (a action) shown() *view.ActionState {
	state := &view.ActionState{ID: a.ID, State: a.State, Answer: a.Answer}
	if a.Job != 0 {
		state.Review = &a.Job
	}
	return state
}

// asState names the fields of an action as the API does.
func asState(raw json.RawMessage) (json.RawMessage, error) {
	var found action
	if err := json.Unmarshal(raw, &found); err != nil {
		return nil, err
	}
	return json.Marshal(found.shown())
}

// body of a change. All fields are optional.
type body struct {
	Deep       *bool       `json:"deep"`
	Writes     *bool       `json:"write_on_github"`
	MaxDollars json.Number `json:"max_dollars"`
	Batch      bool        `json:"batch"`
	StartAt    *time.Time  `json:"start_at"`
	FinishBy   *time.Time  `json:"finish_by"`
	AtOnce     bool        `json:"at_once"`
}

func (b body) order(name string) desk.Order {
	what := desk.Order{Name: name, Deep: b.Deep != nil && *b.Deep, Quiet: b.Writes != nil && !*b.Writes, MaxDollars: b.MaxDollars, Batch: b.Batch, AtOnce: b.AtOnce}
	if b.StartAt != nil {
		what.StartAt = b.StartAt.Unix()
	}
	if b.FinishBy != nil {
		what.FinishBy = b.FinishBy.Unix()
	}
	return what
}

// strict reads exactly one JSON object without unknown fields.
func strict(data []byte, into any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("more than one value")
	}
	return nil
}

// statusOf what becomes of an action.
var statusOf = map[string]int{"running": http.StatusAccepted, "done": http.StatusOK, "refused": http.StatusConflict, "failed": http.StatusBadGateway}

// changes are the addresses that order something.
//
// @relation(REV-099, scope=function)
func (s *server) changes(mux *http.ServeMux) {
	const own = "/repositories/{owner}/{name}"
	for path, one := range map[string]struct {
		name   string
		fields []string // that the body can have. nil: there is no body
	}{
		"PUT " + own + "/pause": {"pause", nil}, "DELETE " + own + "/pause": {"resume", nil}, "PUT " + own + "/activation": {"activate", []string{"write_on_github"}},
		"DELETE " + own + "/activation": {"deactivate", nil}, "POST /repositories/search": {"search", nil}, "POST " + own + "/pulls/{number}/reviews": {"review", []string{"deep"}},
		"POST " + own + "/full-reviews": {"estimate", []string{"deep"}}, "POST /reviews/{id}/start": {"start", []string{"max_dollars", "batch", "start_at", "finish_by"}},
		"POST /reviews/{id}/stop": {"stop", []string{"at_once"}},
	} {
		method, address, _ := strings.Cut(path, " ")
		mux.HandleFunc(method+" "+prefix+address, func(w http.ResponseWriter, r *http.Request) {
			given, err := readBody(r, one.fields)
			if large := new(http.MaxBytesError); errors.As(err, &large) { // RFC 9110, section 15.5.14
				refuse(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("The body has more than %d bytes.", maxBody))
				return
			} else if err != nil {
				refuse(w, http.StatusUnprocessableEntity, "The body is not readable: "+err.Error())
				return
			}
			what := given.order(one.name)
			if r.PathValue("owner") != "" {
				what.Repository = r.PathValue("owner") + "/" + r.PathValue("name")
			}
			if number := r.PathValue("number") + r.PathValue("id"); number != "" {
				if what.Number, err = strconv.ParseInt(number, 10, 64); err != nil || what.Number < 1 {
					refuse(w, http.StatusUnprocessableEntity, "This is no number.")
					return
				}
			}
			state, err := s.order(r.Context(), what)
			if err != nil {
				s.failed(w, r, err)
				return
			}
			write(w, statusOf[state.State], state)
		})
	}
}

func readBody(r *http.Request, allowed []string) (given body, err error) {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return given, fmt.Errorf("it broke off: %w", err)
	}
	if len(data) == 0 {
		return given, nil
	}
	var names map[string]json.RawMessage
	if err := strict(data, &given); err != nil {
		return given, errors.New("it does not fit to the description")
	}
	if json.Unmarshal(data, &names) != nil {
		return given, errors.New("it is no object")
	}
	for name := range names {
		if !slices.Contains(allowed, name) {
			return given, fmt.Errorf("the field %.40q does not belong here", name)
		}
	}
	return given, nil
}

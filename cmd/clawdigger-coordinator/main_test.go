package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/coordinator"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/run"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
)

type object = map[string]any

// world is an invented GitHub with one repository, a broker with an invented model, and the settings for both.
type world struct {
	*testing.T
	folder, settings string
	head, target     string
	mutex            sync.Mutex
	comments         []object
	reviews          []object
	remarks          []object
	checks           []object
	missing          []string // what nobody has expected
	asked            int      // the model
	tokens           []string
}

func (w *world) git(arguments ...string) string {
	w.Helper()
	out, err := exec.Command("git", append([]string{"-C", filepath.Join(w.folder, "a", "b.git"), "-c", "user.name=x", "-c", "user.email=x@example.com"}, arguments...)...).CombinedOutput()
	if err != nil {
		w.Fatal(arguments, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func begin(t *testing.T) *world {
	t.Helper()
	w := &world{T: t, folder: t.TempDir()}
	source := filepath.Join(w.folder, "a", "b.git")
	if out, err := exec.Command("git", "init", "-q", "-b", "main", source).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	w.git("config", "uploadpack.allowAnySHA1InWant", "true")
	write := func(name, text string) string {
		if err := os.WriteFile(filepath.Join(source, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		w.git("add", "-A")
		w.git("commit", "-qm", "x")
		return w.git("rev-parse", "HEAD")
	}
	w.target = write("a.py", "a = 1\n")
	w.git("switch", "-qc", "work")
	w.head = write("b.py", "a = 1\nimport os\n")

	hub := httptest.NewTLSServer(http.HandlerFunc(w.github))
	t.Cleanup(hub.Close)
	certificate := filepath.Join(w.folder, "tls.crt")
	if err := os.WriteFile(certificate, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: hub.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", certificate) // for the program, and for the git that it starts
	t.Setenv("GIT_SSL_CAINFO", certificate)

	for _, name := range []string{"data", "lists", "wake", "mirrors", "engines/1", "engines/2", "desk/web", "desk/api", "desk/broker"} {
		if err := os.MkdirAll(filepath.Join(w.folder, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	w.listen("broker.sock", func(listener net.Listener) {
		_ = http.Serve(listener, http.HandlerFunc(w.broker)) //nolint:gosec // ends with the test
	})
	if real := os.Getenv("CLAWDIGGER_CHECKERS"); real != "" {
		if err := os.Symlink(real, filepath.Join(w.folder, "checkers.sock")); err != nil {
			t.Fatal(err)
		}
	} else {
		w.listen("checkers.sock", func(listener net.Listener) {
			for {
				connection, err := listener.Accept()
				if err != nil {
					return
				}
				_, _ = io.Copy(io.Discard, connection)
				_, _ = io.WriteString(connection, `{"missing": true}`)
				_ = connection.Close()
			}
		})
	}
	if real := os.Getenv("CLAWDIGGER_ENGINE"); real != "" {
		if err := os.Symlink(real, filepath.Join(w.folder, "engines/1/checkers.sock")); err != nil {
			t.Fatal(err)
		}
	} else {
		w.listen("engines/1/checkers.sock", w.engine)
	}
	w.settings = filepath.Join(w.folder, "clawdigger.yml")
	text := "github: {app_id: 1, private_key_file: /none, url: '" + hub.URL + "'}\nrepositories: [a/b]\npublish: [a/b]\nreviews_at_once: 1\nquiet_minutes: 0\n" +
		"web: {sign_in: {password: {name: mole, hash: 'v1:aaaaaaaaaaaaaaaaaaaaaa==:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb='}}}\n"
	for _, name := range []string{"data", "lists", "wake", "mirrors", "engines", "desk"} {
		text += name + ": " + filepath.Join(w.folder, name) + "\n"
	}
	text += "broker: " + filepath.Join(w.folder, "broker.sock") + "\ncheckers: " + filepath.Join(w.folder, "checkers.sock") + "\n"
	if err := os.WriteFile(w.settings, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *world) listen(name string, serve func(net.Listener)) {
	w.Helper()
	listener, err := run.ListenPrivate(filepath.Join(w.folder, name))
	if err != nil {
		w.Fatal(err)
	}
	w.Cleanup(func() { _ = listener.Close() })
	go serve(listener)
}

var numberAtTheEnd = regexp.MustCompile(`/([0-9]+)$`)

// github answers as the real one does, as far as the service asks.
func (w *world) github(out http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/a/b.git/") {
		folder, err := exec.Command("git", "--exec-path").Output()
		if err != nil {
			w.Error(err)
		}
		(&cgi.Handler{Path: filepath.Join(strings.TrimSpace(string(folder)), "git-http-backend"), Env: []string{"GIT_PROJECT_ROOT=" + w.folder, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_COUNT=1",
			"GIT_CONFIG_KEY_0=safe.directory", "GIT_CONFIG_VALUE_0=*"}}).ServeHTTP(out, r)
		return
	}
	w.mutex.Lock()
	defer w.mutex.Unlock()
	var body object
	_ = json.NewDecoder(r.Body).Decode(&body)
	path := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/api/v3/repos/a/b"), "/api")
	pull := object{"number": 5, "title": "T", "body": "B", "state": "open", "draft": false, "mergeable": true, "user": object{"id": 7, "login": "mole"},
		"head": object{"sha": w.head, "ref": "work", "repo": object{"id": 4711}}, "base": object{"sha": w.target, "ref": "main", "repo": object{"id": 4711}}}
	status, answer := http.StatusOK, any(nil)
	isList := r.URL.Query().Get("page") == "" || r.URL.Query().Get("page") == "1"
	list := func(all []object) []object {
		if !isList || all == nil {
			return []object{}
		}
		return all
	}
	bot := object{"id": 9, "login": "digger[bot]"}
	add := func(to *[]object, one object) object {
		one["id"], one["user"] = len(w.comments)+len(w.reviews)+len(w.remarks)+len(w.checks)+1, bot
		*to = append(*to, one)
		return one
	}
	change := func(all []object) any {
		for _, one := range all {
			if parts := numberAtTheEnd.FindStringSubmatch(path); parts != nil && fmt.Sprint(one["id"]) == parts[1] {
				for name, value := range body {
					one[name] = value
				}
				return one
			}
		}
		return nil
	}
	switch what := r.Method + " " + path; {
	case what == "GET ":
		answer = object{"id": 4711, "default_branch": "main"}
	case what == "GET /pulls":
		answer = list([]object{pull})
	case what == "GET /pulls/5":
		answer = pull
	case strings.HasPrefix(what, "GET /contents/"):
		status, answer = http.StatusNotFound, object{"message": "Not Found"}
	case what == "GET /git/ref/heads/main":
		answer = object{"object": object{"sha": w.target}}
	case what == "GET /collaborators/mole/permission":
		answer = object{"permission": "admin", "user": object{"id": 7}}
	case what == "GET /issues/comments":
		answer = []object{}
	case what == "GET /issues/5/comments":
		answer = list(w.comments)
	case what == "POST /issues/5/comments":
		status, answer = http.StatusCreated, add(&w.comments, body)
	case strings.HasPrefix(what, "PATCH /issues/comments/"):
		answer = change(w.comments)
	case what == "GET /pulls/5/reviews":
		answer = list(w.reviews)
	case what == "POST /pulls/5/reviews":
		for _, one := range body["comments"].([]any) {
			remark := one.(object)
			remark["commit_id"], remark["original_line"] = body["commit_id"], remark["line"]
			add(&w.remarks, remark)
		}
		body["state"] = "COMMENTED"
		answer = add(&w.reviews, body)
	case strings.HasPrefix(what, "PUT /pulls/5/reviews/"):
		answer = change(w.reviews)
	case what == "GET /pulls/5/comments":
		answer = list(w.remarks)
	case strings.HasPrefix(what, "GET /compare/"):
		answer = object{"merge_base_commit": object{"sha": w.target}, "files": []object{{"filename": "b.py", "status": "added", "patch": "@@ -0,0 +1,2 @@\n+a = 1\n+import os"}}}
	case what == "POST /graphql":
		answer = object{"data": object{"repository": object{"pullRequest": object{"reviewThreads": object{"pageInfo": object{"hasNextPage": false}, "nodes": []any{}}}}}}
	case what == "POST /check-runs":
		status, answer = http.StatusCreated, add(&w.checks, body)
	case strings.HasPrefix(what, "PATCH /check-runs/"):
		answer = change(w.checks)
	}
	if answer == nil {
		w.missing = append(w.missing, r.Method+" "+r.URL.String())
		status, answer = http.StatusNotFound, object{"message": "Not Found"}
	}
	out.WriteHeader(status)
	_ = json.NewEncoder(out).Encode(answer)
}

func said(content any) object {
	text, _ := json.Marshal(content)
	return object{"id": "m", "type": "message", "role": "assistant", "model": "x", "content": []any{object{"type": "text", "text": string(text)}}, "stop_reason": "end_turn",
		"usage": object{"input_tokens": 10, "output_tokens": 1000, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 0}}
}

// broker gives tokens, and plays the model.
func (w *world) broker(out http.ResponseWriter, r *http.Request) {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	body, _ := io.ReadAll(r.Body)
	var answer any
	switch r.URL.Path {
	case "/v1/app":
		answer = object{"name": "digger[bot]"}
	case "/v1/repositories":
		answer = object{"repositories": object{"a/b": "main"}, "numbers": object{"a/b": 4711}}
	case "/v1/token":
		w.tokens = append(w.tokens, string(body))
		answer = object{"token": "t"}
	case "/claude/v1/messages":
		message := said(object{"summary": "It imports a module.", "parts": []any{}})
		if !bytes.Contains(body, []byte(`"claude-haiku-5-5"`)) {
			none := object{"findings": []any{}, "decisions": []any{}, "earlier": []any{}}
			w.asked++
			switch {
			case w.asked == 1:
				none["findings"] = []any{object{"kind": "defect", "rule": "COR-01", "severity": "high", "path": "b.py", "line": 2, "title": "An odd import", "text": "Text", "analyser": ""}}
			case bytes.Contains(body, []byte("An odd import")): // the counter-check
				none["decisions"] = []any{object{"number": 1, "decision": "keep", "reason": "b.py:2", "severity": "high", "security": false}}
			}
			message = said(none)
		}
		out.Header().Set("Content-Type", "text/event-stream")
		text := message["content"].([]any)[0].(object)["text"]
		message["content"], message["stop_reason"] = []any{}, nil
		for _, event := range []object{
			{"type": "message_start", "message": message},
			{"type": "content_block_start", "index": 0, "content_block": object{"type": "text", "text": ""}},
			{"type": "content_block_delta", "index": 0, "delta": object{"type": "text_delta", "text": text}},
			{"type": "content_block_stop", "index": 0},
			{"type": "message_delta", "delta": object{"stop_reason": "end_turn"}, "usage": object{"output_tokens": 1000}},
			{"type": "message_stop"},
		} {
			line, _ := json.Marshal(event)
			fmt.Fprintf(out, "data: %s\n\n", line)
		}
		return
	default:
		w.missing = append(w.missing, "broker "+r.URL.Path)
		out.WriteHeader(http.StatusNotFound)
	}
	_ = json.NewEncoder(out).Encode(answer)
}

// engine plays the container for reviews: it asks the model once for the review and once for the guide.
func (w *world) engine(listener net.Listener) {
	for {
		connection, err := listener.Accept()
		if err != nil {
			return
		}
		func() {
			defer connection.Close()
			source := bufio.NewReader(connection)
			say := func(line string) string {
				_, _ = io.WriteString(connection, line+"\n")
				answer, _ := source.ReadString('\n')
				return answer
			}
			first, _ := source.ReadString('\n')
			var job struct {
				Base, Head, Guide string
				Pack              int64
				Settings          struct{ Model, Effort string }
			}
			if json.Unmarshal([]byte(first), &job) != nil {
				return
			}
			if _, err := io.CopyN(io.Discard, source, job.Pack); err != nil {
				return
			}
			say(`{"ask":"plan","unread":[],"same":false,"free":false,"skip":"","lines":2}`)
			request := func(model, effort string) string {
				return fmt.Sprintf(`{"model":%q,"max_tokens":32000,"system":[{"type":"text","text":"S"}],"messages":[{"role":"user","content":[{"type":"text","text":"x"}]}],`+
					`"output_config":{"effort":%q,"format":{"type":"json_schema","schema":{}}}}`, model, effort)
			}
			for _, question := range []string{`{"ask":"message","request":` + request(job.Settings.Model, job.Settings.Effort) + `}`,
				`{"ask":"message","guide":true,"request":` + request(job.Guide, "medium") + `}`} {
				if answer := say(question); !strings.Contains(answer, "end_turn") {
					_, _ = io.WriteString(connection, `{"failed":"no answer"}`+"\n")
					return
				}
			}
			fmt.Fprintf(connection, `{"result":{"review":{"head":%q,"base":%q,"model":%q,"reviewed_lines":2,"usage":{"calls":1},"findings":[{"kind":"defect","rule":"COR-01",`+
				`"severity":"high","path":"b.py","line":2,"title":"An odd import","text":"Text"}]},"text":"R","lines":2,"findings":1,`+
				`"guide":{"summary":"It imports a module.","parts":[]}}}`+"\n", job.Head, job.Base, job.Settings.Model)
		}()
	}
}

// until something is true.
func (w *world) until(what string, is func() bool) {
	w.Helper()
	for range 600 {
		w.mutex.Lock()
		done := is()
		w.mutex.Unlock()
		if done {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	w.mutex.Lock()
	defer w.mutex.Unlock()
	w.Fatalf("%s does not happen. Nobody has expected: %q\ncomments %v\nreviews %v\nchecks %v", what, w.missing, w.comments, w.reviews, w.checks)
}

func has(all []object, name, text string) bool {
	return slices.ContainsFunc(all, func(one object) bool { return strings.Contains(fmt.Sprint(one[name]), text) })
}

// order as the web page does.
func (w *world) order(body string) string {
	w.Helper()
	client := http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(w.folder, "desk/web/desk.sock"))
	}}}
	defer client.CloseIdleConnections()
	answer, err := client.Post("http://desk/v1/orders", "application/json", strings.NewReader(`{"person":{"name":"mole","number":0},`+body+`}`))
	if err != nil {
		w.Fatal(err)
	}
	defer answer.Body.Close()
	text, _ := io.ReadAll(answer.Body)
	return string(text)
}

// image of the coordinator, if it is to run in its container. Otherwise it runs in this process.
var image = os.Getenv("CLAWDIGGER_COORDINATOR")

func (w *world) container() string {
	return "coordinator-test-" + filepath.Base(filepath.Dir(w.folder))
}

// serve as the container does, until the context ends.
func (w *world) serve(ctx context.Context) error {
	if image == "" {
		return serve(ctx, w.settings)
	}
	arguments := []string{"run", "--rm", "--name", w.container(), "--network", "host", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--tmpfs", "/tmp",
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), "--volume", w.folder + ":" + w.folder, "--env", "SSL_CERT_FILE", "--env", "GIT_SSL_CAINFO"}
	for _, name := range []string{"CLAWDIGGER_ENGINE", "CLAWDIGGER_CHECKERS"} {
		if real := os.Getenv(name); real != "" {
			arguments = append(arguments, "--volume", filepath.Dir(real)+":"+filepath.Dir(real))
		}
	}
	program := exec.CommandContext(ctx, "docker", append(arguments, image, "-config", w.settings)...)
	program.Cancel = func() error { return exec.Command("docker", "stop", "--time", "35", w.container()).Run() }
	program.Stdout, program.Stderr = os.Stderr, os.Stderr // its log
	if err := program.Run(); ctx.Err() == nil || program.ProcessState.ExitCode() != 0 {
		return fmt.Errorf("the container has ended: %w", err)
	}
	return nil
}

// second start next to one that runs.
func (w *world) second() error {
	if image == "" {
		return serve(w.Context(), w.settings)
	}
	if out, err := exec.Command("docker", "exec", w.container(), "/program", "-config", w.settings).CombinedOutput(); err != nil {
		return errors.New(string(out))
	}
	return nil
}

func (w *world) command(arguments ...string) (string, error) {
	w.Helper()
	if image != "" {
		out, err := exec.Command("docker", append([]string{"exec", w.container(), "/program", "-config", w.settings}, arguments...)...).Output()
		return string(out), err
	}
	settings, err := config.Load(w.settings)
	if err != nil {
		w.Fatal(err)
	}
	var out bytes.Buffer
	err = command(w.Context(), settings, coordinator.Connect(settings), arguments, &out)
	return out.String(), err
}

// From the order of a person to the finished review in the pull request, with real git, real sockets and real HTTPS. With
// CLAWDIGGER_ENGINE and CLAWDIGGER_CHECKERS, the real engine and the real analysers in their containers do the review, see
// tests/coordinator.sh.
//
// @relation(REV-022, REV-903, REV-904, scope=function)
func TestService(t *testing.T) {
	w := begin(t)
	if _, err := w.command("status"); err == nil {
		t.Error("there is no service yet")
	}
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() {
		err := w.serve(ctx)
		if ctx.Err() == nil {
			t.Error("the service has ended by itself:", err)
		}
		ended <- err
	}()
	w.until("the first look", func() bool { _, err := w.command("status", "-healthy"); return err == nil })
	if err := w.second(); err == nil || !strings.Contains(err.Error(), "another coordinator") {
		t.Error("two of them work with the same data", err)
	}
	for _, side := range []string{"web", "api", "broker"} {
		if about, err := os.Stat(filepath.Join(w.folder, "desk", side, "desk.sock")); err != nil || about.Mode().Perm() != 0o600 {
			t.Error(side, about, err)
		}
	}
	if len(w.reviews)+len(w.comments) != 0 {
		t.Error("a pull request that was open before gets a review")
	}
	if answer := w.order(`"name":"review","repository":"a/b","number":5`); !strings.Contains(answer, "is ordered") {
		t.Fatal(answer)
	}
	w.until("the review", func() bool { return len(w.reviews) == 1 })
	w.until("the end of its check", func() bool { return has(w.checks, "conclusion", "neutral") })
	w.mutex.Lock()
	if !has(w.comments, "body", "It imports a module.") || !has(w.remarks, "body", "An odd import") || !has(w.checks, "head_sha", w.head) {
		t.Errorf("%v\n%v\n%v", w.comments, w.remarks, w.checks)
	}
	if len(w.missing) != 0 {
		t.Errorf("nobody has expected %q", w.missing)
	}
	w.mutex.Unlock()

	if out, err := w.command("check"); err != nil || !strings.Contains(out, "ok:       a/b: write reviews") || !strings.Contains(out, "ok:       API key for Claude") || !strings.Contains(out, "ok:       containers for reviews") {
		t.Error(out, err)
	}
	if out, err := w.command("check", "-quiet"); err != nil || out != "" {
		t.Error(out, err)
	}
	out, err := w.command("status")
	if err != nil || !strings.Contains(out, "a/b#5") || !strings.Contains(out, "done  0.0") || !strings.Contains(out, "5 hours: 0.0") {
		t.Error(out, err)
	}
	if out, err := w.command("show", "2"); err != nil || !strings.HasPrefix(out, "a/b#5 T\n") ||
		os.Getenv("CLAWDIGGER_CHECKERS") != "" && !strings.Contains(out, "| ruff | 1 | ran | ") {
		t.Error(out, err)
	}
	if out, err := w.command("review", "-deep", "a/b#5"); err != nil || !strings.HasPrefix(out, "job ") {
		t.Error(out, err)
	}
	if out, err := w.command("publish", "2"); err != nil {
		t.Error(out, err)
	}
	for _, wrong := range [][]string{{"show", "1"}, {"show"}, {"show", "x"}, {"review", "a/b"}, {"review", "c/d#5"}, {"dance"}, {"status", "-x"}} {
		if out, err := w.command(wrong...); err == nil {
			t.Error(wrong, out)
		}
	}
	stop()
	select {
	case err := <-ended:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(40 * time.Second):
		t.Error("it does not end")
	}
}

func TestServiceNeedsItsSockets(t *testing.T) {
	w := begin(t)
	if err := os.RemoveAll(filepath.Join(w.folder, "desk/api")); err != nil {
		t.Fatal(err)
	}
	if err := serve(t.Context(), w.settings); err == nil || !strings.Contains(err.Error(), "the socket for api") {
		t.Error(err)
	}
}

func TestStatusWithoutALookIsNotHealthy(t *testing.T) {
	w := begin(t)
	settings, err := config.Load(w.settings)
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(t.Context(), coordinator.Database(settings))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, one := range []struct {
		ago   time.Duration
		alive bool
	}{{time.Hour, false}, {time.Minute, true}} {
		if _, err := w.command("status", "-healthy"); err == nil {
			t.Error("without a sign")
		}
		if err := s.Sign(t.Context(), "poll", time.Now().Add(-one.ago)); err != nil {
			t.Fatal(err)
		}
		if _, err := w.command("status", "-healthy"); (err == nil) != one.alive {
			t.Error(one.ago, err)
		}
	}
}

func TestPublishSaysWhyNot(t *testing.T) {
	ctx, now := t.Context(), time.Now()
	settings, err := config.Parse("github: {app_id: 1, private_key_file: /k}\nrepositories: [a/b, a/quiet]\npublish: [a/b]\ndata: " + t.TempDir() + "\n")
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(ctx, coordinator.Database(settings))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.KeepInstalled(ctx, settings.URL, []platform.Installed{{Number: 1, Name: "a/b"}, {Number: 2, Name: "a/quiet"}, {Number: 3, Name: "a/off"}}, now); err != nil {
		t.Fatal(err)
	}
	for _, one := range []store.Order{{Repository: 1, Number: 5, Head: "old"}, {Repository: 1, Number: 5, Head: "new"}, {Repository: 2, Number: 5, Head: "x"}} {
		if _, _, err := s.Add(ctx, one, now); err != nil {
			t.Fatal(err)
		}
		held, err := s.Claim(ctx, now, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.KeepReview(ctx, held.Lease, store.Review{Data: []byte("{}"), Settings: []byte("{}")}, one.Repository == 1, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(s.Activate(ctx, 3, store.Publish), s.Deactivate(ctx, 3, now)); err != nil {
		t.Fatal(err)
	}
	// Nobody would review that.
	if err := command(ctx, settings, coordinator.Outside{Now: time.Now, Platform: pulls{number: 3}}, []string{"review", "a/off#5"}, io.Discard); err == nil || !strings.Contains(err.Error(), "a/off is not active") {
		t.Error(err)
	}
	for job, want := range map[string]string{"1": "a newer review", "2": "", "3": "a/quiet: the service does not write", "9": "has no review"} {
		err := command(ctx, settings, coordinator.Outside{Now: time.Now}, []string{"publish", job}, io.Discard)
		if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Error(job, err)
		}
	}
}

// pulls is a platform that only knows one pull request.
type pulls struct {
	coordinator.Platform
	number int64
}

func (p pulls) Pull(context.Context, string, int) (platform.Pull, error) {
	return platform.Pull{Number: 5, RepositoryNumber: p.number, Head: "h", Open: true}, nil
}

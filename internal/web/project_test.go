package web

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/version"
)

// outside is what GitHub tells about the project, instead of the real one. Everything else goes to the invented GitHub.
type outside struct {
	hub     http.RoundTripper
	mutex   sync.Mutex
	answers map[string]string // by the address, without it: an error
	asked   []string
}

func (o *outside) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "api.github.com" {
		return o.hub.RoundTrip(r)
	}
	o.mutex.Lock()
	defer o.mutex.Unlock()
	o.asked = append(o.asked, r.URL.String())
	answer, known := o.answers[r.URL.String()]
	if !known {
		return nil, errors.New("down")
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(answer)), Header: http.Header{}, Request: r}, nil
}

func (o *outside) say(answers map[string]string) {
	o.mutex.Lock()
	defer o.mutex.Unlock()
	o.answers = answers
}

func (o *outside) count() int {
	o.mutex.Lock()
	defer o.mutex.Unlock()
	return len(o.asked)
}

const (
	aboutProject = "https://api.github.com/repos/the78mole/ClawDiggerTunnelVision"
	aboutRelease = aboutProject + "/releases/latest"
)

// until the web page shows something that it has asked for in the background.
func (w *world) until(path, want string) string {
	w.Helper()
	for range 500 {
		if page := w.get(path); strings.Contains(page, want) {
			return page
		}
		time.Sleep(10 * time.Millisecond)
	}
	w.Fatalf("%s never shows %q", path, want)
	return ""
}

// @relation(REV-126, scope=function)
func TestStarsAreAskedForRarely(t *testing.T) {
	from := &outside{}
	stars := newStars(&http.Client{Transport: from})
	if stars.age != 6*time.Hour || stars.address != aboutProject {
		t.Error(stars.age, stars.address)
	}
	wait := func(asked int) {
		t.Helper()
		for range 500 {
			stars.mutex.Lock()
			next := stars.next
			stars.mutex.Unlock()
			if from.count() == asked && time.Until(next) > 5*time.Hour {
				time.Sleep(20 * time.Millisecond) // for the answer, and for a question too many
				if from.count() != asked {
					break
				}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal(from.count(), "questions instead of", asked)
	}
	shown := ""
	for i, one := range []struct{ answer, want string }{{"", ""}, {`{"stargazers_count": 5}`, "5"}, {`{"stargazers_count": "<b>"}`, "5"}, {`[]`, "5"}, {"", "5"}, {`{"stargazers_count": 1234}`, "1234"}} {
		from.say(map[string]string{aboutProject: one.answer})
		if one.answer == "" {
			from.say(nil)
		}
		stars.mutex.Lock()
		stars.next = time.Time{} // six hours later
		stars.mutex.Unlock()
		if got := stars.get(); got != shown {
			t.Errorf("%d: the page waits for an answer: %q", i, got)
		}
		wait(i + 1)
		for range 3 {
			shown = stars.get()
		}
		if wait(i + 1); shown != one.want {
			t.Errorf("%d: %q instead of %q", i, shown, one.want)
		}
	}
}

var links = regexp.MustCompile(`<a [^>]*>`)

// The browser only gets links. It asks nobody else by itself.
//
// @relation(REV-059, REV-104, REV-126, scope=function)
func TestLinksToOtherSites(t *testing.T) {
	w := begin(t, "")
	const newTab = `target="_blank" rel="noopener"`
	check := func(path, page string) {
		t.Helper()
		w.has(page, `<div class="project"><a href="https://github.com/the78mole/ClawDiggerTunnelVision" `+newTab, `<a href="https://the78mole.github.io/ClawDiggerTunnelVision/" `+newTab+`>Pages</a>`)
		for _, link := range links.FindAllString(page, -1) {
			isOutside := strings.Contains(link, `href="http`) && !strings.Contains(link, `href="https://digger.lan/`) // its own address
			if isOutside != strings.Contains(link, newTab) || !isOutside && strings.Contains(link, "target=") {
				t.Errorf("%s: %s", path, link)
			}
		}
		for _, from := range regexp.MustCompile(`<(?:script|img|link|iframe|source)[^>]*(?:src|href)="([^"]*)"`).FindAllStringSubmatch(page, -1) {
			if !strings.HasPrefix(from[1], "/") || strings.HasPrefix(from[1], "//") {
				t.Errorf("%s loads %s", path, from[1])
			}
		}
	}
	page := w.get("/sign-in")
	check("/sign-in", page)
	w.hasNot(page, "stargazers") // nobody knows the number
	w.project.say(map[string]string{aboutProject: `{"stargazers_count": 1234}`})
	w.signIn()
	w.hasNot(w.get("/"), "stargazers") // and does not ask again at once
	w.cookie = ""

	w = begin(t, "")
	w.project.say(map[string]string{aboutProject: `{"stargazers_count": 1234}`})
	const stars = `<a href="https://github.com/the78mole/ClawDiggerTunnelVision/stargazers" ` + newTab + ` aria-label="1234 stars">★ 1,234</a>`
	check("/sign-in", w.until("/sign-in", stars))
	w.signIn()
	w.reviewed(5, nasty)
	w.offer(1)
	outsideLinks := 0
	for _, path := range []string{"/", "/repositories", "/repositories/a/b", "/repositories/c/new", "/consumption", "/jobs/1", "/jobs/2", "/tokens", "/nothing"} {
		got := w.send("GET", path, "", nil)
		check(path, got.text)
		w.has(got.text, stars)
		outsideLinks += strings.Count(got.text, newTab)
		if policy := got.head.Get("Content-Security-Policy"); !strings.Contains(policy, "default-src 'none'") || strings.Contains(policy, "http") {
			t.Error(path, policy)
		}
	}
	if outsideLinks <= 9*4 {
		t.Error("the pages have no other links outside", outsideLinks)
	}
	w.has(w.get("/web.css"), `grid-template: "shaft project" auto`, `.project { grid-area: project; display: flex; flex-wrap: wrap; gap: 0 1rem; justify-content: flex-end;`) // at the top on the right
}

// @relation(REV-091, scope=function)
func TestVersionAndUpdates(t *testing.T) {
	before := version.Number
	t.Cleanup(func() { version.Number = before })
	for _, one := range []struct{ own, newest, shown, hidden string }{
		{"0.9.1", "v0.10.0", "Update to 0.10.0 available", "up to date"}, {"0.10.0", "0.10.0", "up to date", "Update to"}, {"0.10.1", "0.10.0", "up to date", "Update to"},
		{"0.10.0", "", "Version 0.10.0", "up to date"}, {"0.10.0", "v1.0.0<script>", "Version 0.10.0", "Update to"}, {"0.0.0", "0.10.0", "Version 0.0.0", "Update to"},
	} {
		version.Number = one.own
		w := begin(t, "web: {open_to_everyone: true}\n")
		if one.newest != "" {
			w.project.say(map[string]string{aboutRelease: fmt.Sprintf(`{"tag_name": %q}`, one.newest), aboutProject: `{"stargazers_count": 7}`})
		}
		w.until("/", one.shown)
		for range 100 { // both questions have gone out
			if w.project.count() >= 2 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(20 * time.Millisecond)
		for _, path := range []string{"/", "/repositories", "/consumption", "/nothing"} {
			page := w.send("GET", path, "", nil).text
			w.has(page, "Version "+one.own, one.shown)
			w.hasNot(page, one.hidden)
			address := "https://github.com/the78mole/ClawDiggerTunnelVision/releases/tag/v" + strings.TrimPrefix(one.newest, "v")
			if strings.Contains(page, `href="`+address+`"`) != strings.HasPrefix(one.shown, "Update") {
				t.Error(one, path)
			}
		}
		w.project.mutex.Lock()
		if slices.Sort(w.project.asked); !slices.Equal(w.project.asked, []string{aboutProject, aboutRelease}) {
			t.Error(w.project.asked)
		}
		w.project.mutex.Unlock()
	}
	if address, err := url.Parse(newNewest(nil).address); err != nil || address.String() != aboutRelease {
		t.Error(address, err)
	}
}

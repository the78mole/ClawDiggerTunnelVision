package web

// What the web page shows about the project ClawDigger itself: links, stars and the newest version.

import (
	"context"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/version"
)

const projectName = "the78mole/ClawDiggerTunnelVision"

type project struct{ Repository, Pages, Sponsor string }

var theProject = project{"https://github.com/" + projectName, "https://the78mole.github.io/ClawDiggerTunnelVision/", "https://github.com/sponsors/the78mole"}

// news is something that GitHub knows about the project. The page never waits for it, and without an answer it stays empty. The
// web page asks, not the browser, so no visitor is known to anybody else.
//
// @relation(REV-126, scope=class)
type news struct {
	what, address string
	age           time.Duration // until it is asked for again, also after an error
	client        *http.Client
	read          func(answer map[string]any) string // empty: unusable
	mutex         sync.Mutex
	next          time.Time
	value         string
}

func (n *news) get() string {
	n.mutex.Lock()
	defer n.mutex.Unlock()
	if now := time.Now(); n.client != nil && !now.Before(n.next) {
		n.next = now.Add(n.age)
		go n.refresh()
	}
	return n.value
}

// refresh keeps the last answer after an error.
func (n *news) refresh() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, n.address, nil)
	answer := map[string]any{}
	if err == nil {
		request.Header.Set("Accept", "application/vnd.github+json")
		err = askGitHub(n.client, request, &answer)
	}
	if err != nil {
		slog.Info("something about the project is not known", "what", n.what, "error", err)
		return
	}
	if value := n.read(answer); value != "" {
		n.mutex.Lock()
		defer n.mutex.Unlock()
		n.value = value
	}
}

var release = regexp.MustCompile(`^[0-9]{1,6}(\.[0-9]{1,6}){2}$`)

// @relation(REV-059, scope=function)
func newStars(client *http.Client) *news {
	return &news{what: "the number of stars", address: "https://api.github.com/repos/" + projectName, age: 6 * time.Hour, client: client, read: func(answer map[string]any) string {
		count, ok := answer["stargazers_count"].(float64)
		if !ok || count < 0 {
			return ""
		}
		return strconv.Itoa(int(count))
	}}
}

// @relation(REV-091, scope=function)
func newNewest(client *http.Client) *news {
	return &news{what: "the newest release", address: "https://api.github.com/repos/" + projectName + "/releases/latest", age: time.Hour, client: client, read: func(answer map[string]any) string {
		tag, _ := answer["tag_name"].(string)
		if tag = strings.TrimPrefix(tag, "v"); release.MatchString(tag) {
			return tag
		}
		return ""
	}}
}

// isNewer is "yes", "no", or empty if the two cannot be compared, because one is not known or not from a release.
//
// @relation(REV-091, scope=function)
func isNewer(newest, own string) string {
	if !release.MatchString(newest) || !release.MatchString(own) || own == version.Own {
		return ""
	}
	a, b := strings.Split(newest, "."), strings.Split(own, ".")
	for i := range a {
		one, _ := strconv.Atoi(a[i])
		other, _ := strconv.Atoi(b[i])
		if one != other {
			return map[bool]string{true: "yes", false: "no"}[one > other]
		}
	}
	return "no"
}

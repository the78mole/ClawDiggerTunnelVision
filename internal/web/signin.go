package web

// Who may use the web page: accounts of GitHub, and a name with a password for when GitHub is not available.
//
// Sessions only stand in the memory of the web page, so a restart ends all of them. The token that GitHub gives for a person is
// only used to ask for the number of the account, and then forgotten.
//
// @relation(REV-057, scope=file)

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/scrypt"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/github"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/rights"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/secret"
)

const (
	sessionCookie = "clawdigger-session"
	startedCookie = "clawdigger-github" // of the browser that has gone to GitHub
	startPath     = "/sign-in/github"
	callbackPath  = startPath + "/callback"

	lifetime        = 24 * time.Hour // until a person has to sign in again
	startedLifetime = 10 * time.Minute
	maxSessions     = 10_000
	// MinPassword is how many characters a password needs at least.
	MinPassword = 12
	// After this many wrong passwords in a row, only one attempt per wrongPause is checked.
	freeAttempts = 5
	wrongPause   = 30 * time.Second
)

var randomPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

func random() string {
	data := make([]byte, 32)
	_, _ = rand.Read(data) // never fails, see its documentation
	return base64.RawURLEncoding.EncodeToString(data)
}

// signInError means that nobody was signed in. The text is one of the page, and the values fill its gaps.
type signInError struct {
	Text   string
	Values []any
}

func (e *signInError) Error() string { return e.Text }

func refuse(text string, values ...any) error { return &signInError{text, values} }

// derive costs 64 MB and noticeable time, also for somebody who tries passwords (values of OWASP).
func derive(password string, salt []byte) ([]byte, error) {
	return scrypt.Key([]byte(password), salt, 1<<16, 8, 2, 32)
}

// HashOf a password is what stands in the settings. "v1" names the parameters.
//
// @relation(REV-124, scope=function)
func HashOf(password string) (string, error) {
	if len([]rune(password)) < MinPassword {
		return "", fmt.Errorf("the password needs at least %d characters", MinPassword)
	}
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	key, err := derive(password, salt)
	return "v1:" + base64.URLEncoding.EncodeToString(salt) + ":" + base64.URLEncoding.EncodeToString(key), err
}

type passwordSignIn struct {
	name           string
	salt, expected []byte
	now            func() time.Time
	mutex          sync.Mutex // one at a time, because each needs much memory
	wrong          int
	next           time.Time
}

func newPassword(settings config.PasswordSignIn, now func() time.Time) (*passwordSignIn, error) {
	parts := strings.Split(settings.Hash, ":")
	if len(parts) != 3 || parts[0] != "v1" {
		return nil, errors.New("web.sign_in.password.hash is damaged, create it again")
	}
	salt, err := base64.URLEncoding.DecodeString(parts[1])
	expected, failed := base64.URLEncoding.DecodeString(parts[2])
	if err != nil || failed != nil || len(expected) != 32 {
		return nil, errors.New("web.sign_in.password.hash is damaged, create it again")
	}
	return &passwordSignIn{name: settings.Name, salt: salt, expected: expected, now: now}, nil
}

// isRight compares both in any case, so that the time does not tell which one is wrong.
//
// @relation(REV-124, scope=function)
func (p *passwordSignIn) isRight(name, password string) (bool, error) {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	if p.now().Before(p.next) {
		return false, refuse("Too many wrong passwords. Wait {} seconds.", int(wrongPause.Seconds()))
	}
	key, err := derive(password, p.salt)
	if err != nil {
		return false, err
	}
	right := subtle.ConstantTimeCompare(key, p.expected)&subtle.ConstantTimeCompare([]byte(name), []byte(p.name)) == 1
	if right {
		p.wrong = 0
	} else if p.wrong++; p.wrong >= freeAttempts {
		p.next = p.now().Add(wrongPause)
	}
	return right, nil
}

// gitHubSignIn with OAuth 2.0, a state and PKCE (RFC 6749, section 10.12, and RFC 7636).
type gitHubSignIn struct {
	settings config.GitHubSignIn
	url      string
	address  string // of the web page
	secret   string
	client   *http.Client
	isListed func(ctx context.Context, who rights.Creator) (bool, error)
}

func newGitHub(settings config.Settings, d *Desk, client *http.Client) (*gitHubSignIn, error) {
	key, err := secret.Read(settings.GitHubSignIn.ClientSecretFile)
	if err != nil {
		return nil, err
	}
	return &gitHubSignIn{*settings.GitHubSignIn, settings.URL, settings.WebAddress, key, client, func(ctx context.Context, who rights.Creator) (bool, error) {
		var answer struct{ Allowed bool }
		err := d.ask(ctx, http.MethodPost, "/v1/sign-in", person(who), &answer)
		return answer.Allowed, err
	}}, nil
}

// start gives the page of GitHub, and the cookie by which the browser is recognised when it comes back.
func (g *gitHubSignIn) start() (address, cookie string) {
	state, verifier := random(), random()
	challenge := sha256.Sum256([]byte(verifier))
	question := url.Values{"client_id": {g.settings.ClientID}, "redirect_uri": {g.address + callbackPath}, "state": {state},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}, "code_challenge_method": {"S256"}, "allow_signup": {"false"}}
	return g.url + "/login/oauth/authorize?" + question.Encode(), state + "." + verifier
}

// finish gives the account, if it may sign in.
//
// @relation(REV-124, scope=function)
func (g *gitHubSignIn) finish(ctx context.Context, cookie, state, code string) (rights.Creator, error) {
	expected, verifier, _ := strings.Cut(cookie, ".")
	if !randomPattern.MatchString(expected) || !randomPattern.MatchString(verifier) || subtle.ConstantTimeCompare([]byte(expected), []byte(state)) != 1 {
		return rights.Creator{}, refuse("This sign-in has expired. Please start again.")
	}
	if code == "" {
		return rights.Creator{}, refuse("GitHub has not confirmed the sign-in.")
	}
	who, err := g.person(ctx, code, verifier)
	if err != nil {
		slog.Error("sign-in with GitHub", "error", err)
		return rights.Creator{}, refuse("GitHub has not confirmed the sign-in. The log of the web page says why.")
	}
	allowed, err := g.isListed(ctx, who)
	if err != nil {
		return rights.Creator{}, err
	}
	if !allowed {
		slog.Warn("sign-in refused, see web.sign_in.github.accounts", "account", who.Name, "number", who.Number)
		return rights.Creator{}, refuse("The GitHub account {} may not sign in here. Its number is {}.", who.Name, who.Number)
	}
	return who, nil
}

func (g *gitHubSignIn) person(ctx context.Context, code, verifier string) (rights.Creator, error) {
	form := url.Values{"client_id": {g.settings.ClientID}, "client_secret": {g.secret}, "code": {code}, "redirect_uri": {g.address + callbackPath}, "code_verifier": {verifier}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, g.url+"/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return rights.Creator{}, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var token struct {
		AccessToken string `json:"access_token"`
		Error       string // GitHub also answers errors with the status 200
	}
	if err := g.ask(request, &token); err != nil {
		return rights.Creator{}, err
	}
	if token.AccessToken == "" {
		return rights.Creator{}, fmt.Errorf("no token: %.100q", token.Error)
	}
	if request, err = http.NewRequestWithContext(ctx, http.MethodGet, github.API(g.url)+"/user", nil); err != nil {
		return rights.Creator{}, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("Authorization", "Bearer "+token.AccessToken)
	var account struct {
		ID    int64
		Login string
	}
	if err := g.ask(request, &account); err != nil {
		return rights.Creator{}, err
	}
	if account.ID <= 0 || account.Login == "" {
		return rights.Creator{}, errors.New("the answer about the account is not readable")
	}
	return rights.Creator{Name: account.Login, Number: account.ID}, nil
}

func (g *gitHubSignIn) ask(request *http.Request, answer any) error {
	return askGitHub(g.client, request, answer)
}

func askGitHub(client *http.Client, request *http.Request, answer any) error {
	request.Header.Set("User-Agent", "clawdigger")
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub answers %d", response.StatusCode)
	}
	return json.Unmarshal(data, answer)
}

// signIn has the ways to sign in and the sessions. Without web.sign_in in the settings, everybody may use the page.
type signIn struct {
	password *passwordSignIn
	github   *gitHubSignIn
	now      func() time.Time
	mutex    sync.Mutex
	sessions map[[32]byte]session // by the hash of their cookie
}

type session struct {
	who   rights.Creator
	until time.Time
}

func newSignIn(settings config.Settings, d *Desk, client *http.Client, now func() time.Time) (*signIn, error) {
	ways := &signIn{now: now, sessions: map[[32]byte]session{}}
	var err error
	if settings.Password != nil {
		if ways.password, err = newPassword(*settings.Password, now); err != nil {
			return nil, err
		}
	}
	if settings.GitHubSignIn != nil {
		if ways.github, err = newGitHub(settings, d, client); err != nil {
			return nil, err
		}
	}
	return ways, nil
}

func (s *signIn) isNeeded() bool { return s.password != nil || s.github != nil }

// of a request. ok: this person may use the page.
//
// @relation(REV-050, scope=function)
func (s *signIn) of(r *http.Request) (who rights.Creator, ok bool) {
	if !s.isNeeded() {
		return rights.Creator{}, true
	}
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return rights.Creator{}, false
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	found := s.sessions[sha256.Sum256([]byte(cookie.Value))]
	return found.who, s.now().Before(found.until)
}

func (s *signIn) byPassword(name, password string) (token string, err error) {
	right, err := s.password.isRight(name, password)
	if err != nil {
		return "", err
	}
	if !right {
		slog.Warn("sign-in refused: wrong name or password")
		return "", refuse("The name or the password is wrong.")
	}
	return s.begin(rights.Creator{Name: name}), nil
}

// begin a session. Gives what the browser keeps.
func (s *signIn) begin(who rights.Creator) string {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	now := s.now()
	for key, one := range s.sessions {
		if !now.Before(one.until) || len(s.sessions) >= maxSessions {
			delete(s.sessions, key)
		}
	}
	token := random()
	s.sessions[sha256.Sum256([]byte(token))] = session{who, now.Add(lifetime)}
	slog.Info("somebody has signed in", "name", who.Name, "number", who.Number)
	return token
}

func (s *signIn) end(r *http.Request) {
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		s.mutex.Lock()
		defer s.mutex.Unlock()
		delete(s.sessions, sha256.Sum256([]byte(cookie.Value)))
	}
}

// keep something in the browser. Scripts cannot read it, and other web pages cannot send forms with it. Lax, because with Strict
// the browser would not send it on the way back from GitHub.
func keep(w http.ResponseWriter, name, value string, age time.Duration, encrypted bool) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: int(age.Seconds()), HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: encrypted})
}

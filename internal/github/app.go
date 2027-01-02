// Package github proves to GitHub that requests come from the GitHub App, and gets access tokens for single
// repositories. https://docs.github.com/apps/creating-github-apps/authenticating-with-a-github-app
//
// @relation(REV-019, scope=file)
package github

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/repository"
)

const (
	publicURL = "https://github.com"
	version   = "2022-11-28" // also known to older versions of GitHub Enterprise Server
	// A page of 100 comments with 65,536 characters each, all of them written in the longest way (\u003c), has 39 MB. If that
	// were too long, strangers could make a pull request unreadable.
	maxAnswer = 64 << 20
	maxPages  = 20
	maxOthers = 10
	// GitHub is asked again for a right that it has refused after this time.
	patience = 5 * time.Minute
	// A token ends after an hour. This long before, there is a new one.
	reserve = 5 * time.Minute
)

// Error of GitHub, or 0 as the status if there was no answer.
type Error struct {
	Status int
	Text   string
}

func (e *Error) Error() string { return e.Text }

// Repeated is a refusal that somebody has heard of before.
type Repeated struct{ Err *Error }

func (r *Repeated) Error() string { return r.Err.Text }
func (r *Repeated) Unwrap() error { return r.Err }

// Permissions of a token, such as contents: read.
type Permissions map[string]string

// App is the GitHub App.
type App struct {
	api    string
	id     int64
	key    *rsa.PrivateKey
	client *http.Client
	now    func() time.Time
	// accounts that may use the app, in lower case. Everybody can install an app that is public.
	accounts map[string]bool

	mutex   sync.Mutex
	tokens  map[string]Token
	refused map[string]refusal
	name    string
}

type refusal struct {
	err *Error
	at  time.Time
}

// Token gives access to one repository.
type Token struct {
	Secret string
	Until  time.Time
}

// String keeps the secret out of logs.
func (Token) String() string { return "(token)" }

// API is the address of the API that belongs to the web page url.
//
// @relation(REV-035, scope=function)
func API(url string) string {
	if url == publicURL {
		return "https://api.github.com"
	}
	return url + "/api/v3"
}

// New takes the key as GitHub gives it, in a PEM file. The app only works for these accounts, whoever else installs it.
//
// @relation(REV-906, scope=function)
func New(url string, id int64, key string, accounts []string) (*App, error) {
	parsed, err := parseKey(key)
	if err != nil {
		return nil, err
	}
	a := &App{api: API(url), id: id, key: parsed, now: time.Now, accounts: map[string]bool{}, tokens: map[string]Token{}, refused: map[string]refusal{}, client: newClient()}
	for _, one := range accounts {
		a.accounts[strings.ToLower(one)] = true
	}
	return a, nil
}

func parseKey(text string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(text))
	if block == nil {
		return nil, errors.New("the private key of the GitHub App is no PEM file")
	}
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		other, otherErr := x509.ParsePKCS8PrivateKey(block.Bytes)
		var isRSA bool
		if key, isRSA = other.(*rsa.PrivateKey); otherErr != nil || !isRSA {
			return nil, errors.New("the private key of the GitHub App is not usable") // without details of the key
		}
	}
	if key.N.BitLen() < 2048 { // RFC 7518, section 3.3
		return nil, errors.New("the private key of the GitHub App has less than 2048 bits")
	}
	return key, nil
}

// proof shows for some minutes that a request comes from the app: a JWT (RFC 7519) with RS256 (RFC 7518, section 3.3).
func (a *App) proof() (string, error) {
	now := a.now().Unix()
	claims, err := json.Marshal(map[string]any{"iat": now - 60, "exp": now + 540, "iss": fmt.Sprint(a.id)})
	if err != nil {
		return "", err
	}
	encode := base64.RawURLEncoding.EncodeToString
	signed := encode([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + encode(claims)
	sum := sha256.Sum256([]byte(signed))
	signature, err := rsa.SignPKCS1v15(rand.Reader, a.key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signed + "." + encode(signature), nil
}

type installation struct {
	ID          int64       `json:"id"`
	Permissions Permissions `json:"permissions"`
	SuspendedAt *string     `json:"suspended_at"`
	Account     struct {
		Login string `json:"login"`
	} `json:"account"`
}

func (a *App) allows(account string) bool { return a.accounts[strings.ToLower(account)] }

// Token gives one for this repository with no more than these rights.
func (a *App) Token(ctx context.Context, name string, rights Permissions) (Token, bool, error) {
	if !repository.Valid(name) {
		return Token{}, false, &Error{Text: "no name of a repository"}
	}
	kind, err := json.Marshal(rights) // sorted by key
	if err != nil {
		return Token{}, false, err
	}
	place := strings.ToLower(name) + " " + string(kind)
	a.mutex.Lock()
	known, ok := a.tokens[place]
	before, wasRefused := a.refused[place]
	a.mutex.Unlock()
	if ok && a.now().Before(known.Until.Add(-reserve)) {
		return known, false, nil
	}
	if wasRefused && a.now().Before(before.at.Add(patience)) {
		return Token{}, false, &Repeated{before.err}
	}
	found, err := a.installation(ctx, name)
	if err != nil {
		return Token{}, false, err
	}
	_, short, _ := strings.Cut(name, "/")
	token, err := a.issue(ctx, found.ID, map[string]any{"repositories": []string{short}, "permissions": rights}, rights)
	a.mutex.Lock()
	defer a.mutex.Unlock()
	if of := (*Error)(nil); errors.As(err, &of) && of.Status == http.StatusUnprocessableEntity { // a right is missing, until a person gives it
		a.refused[place] = refusal{of, a.now()}
		if wasRefused {
			err = &Repeated{of}
		}
	}
	if err != nil {
		return Token{}, false, err
	}
	delete(a.refused, place)
	for old, one := range a.tokens {
		if !a.now().Before(one.Until) {
			delete(a.tokens, old)
		}
	}
	a.tokens[place] = token
	return token, true, nil
}

// Forget what was refused in a repository, because a person may have given the right just now.
func (a *App) Forget(name string) {
	a.mutex.Lock()
	defer a.mutex.Unlock()
	maps.DeleteFunc(a.refused, func(place string, _ refusal) bool { return strings.HasPrefix(place, strings.ToLower(name)+" ") })
}

// @relation(REV-906, scope=function)
func (a *App) installation(ctx context.Context, name string) (installation, error) {
	owner, _, _ := strings.Cut(name, "/")
	if !a.allows(owner) {
		return installation{}, notAllowed(owner)
	}
	var found installation
	if err := a.call(ctx, http.MethodGet, "/repos/"+name+"/installation", "", nil, &found); err != nil {
		return installation{}, err
	}
	if found.ID <= 0 || found.Account.Login == "" {
		return installation{}, &Error{Text: "GitHub gave no usable answer about the installation"}
	}
	if !a.allows(found.Account.Login) { // the repository has moved
		return installation{}, notAllowed(found.Account.Login)
	}
	return found, nil
}

func notAllowed(account string) error {
	return &Error{http.StatusForbidden, fmt.Sprintf("the account %q is not in github.accounts of the settings", account)}
}

func (a *App) issue(ctx context.Context, id int64, body map[string]any, rights Permissions) (Token, error) {
	var answer struct {
		Token       string      `json:"token"`
		ExpiresAt   time.Time   `json:"expires_at"`
		Permissions Permissions `json:"permissions"`
	}
	if err := a.call(ctx, http.MethodPost, fmt.Sprintf("/app/installations/%d/access_tokens", id), "", body, &answer); err != nil {
		return Token{}, err
	}
	if answer.Token == "" || !a.now().Before(answer.ExpiresAt) {
		return Token{}, &Error{Text: "GitHub gave no usable token"}
	}
	for right, level := range answer.Permissions {
		if wanted, asked := rights[right]; !asked || level != wanted {
			return Token{}, &Error{Text: "GitHub gave a token with other rights than asked for: " + right}
		}
	}
	return Token{answer.Token, answer.ExpiresAt}, nil
}

// Granted are the rights that the app has in a repository.
func (a *App) Granted(ctx context.Context, name string) (Permissions, error) {
	if !repository.Valid(name) {
		return nil, &Error{Text: "no name of a repository"}
	}
	found, err := a.installation(ctx, name)
	return found.Permissions, err
}

// Name of the account with which the app writes.
func (a *App) Name(ctx context.Context) (string, error) {
	a.mutex.Lock()
	name := a.name
	a.mutex.Unlock()
	if name != "" {
		return name, nil
	}
	var answer struct{ Slug string }
	if err := a.call(ctx, http.MethodGet, "/app", "", nil, &answer); err != nil {
		return "", err
	}
	if answer.Slug == "" {
		return "", &Error{Text: "GitHub gave no name of the app"}
	}
	a.mutex.Lock()
	defer a.mutex.Unlock()
	a.name = answer.Slug + "[bot]"
	return a.name, nil
}

// Installed repository.
type Installed struct {
	Number int64 // never changes, unlike the name
	Branch string
}

// Reachable is where the app is installed.
type Reachable struct {
	Repositories map[string]Installed // by name, only of accounts that are allowed
	Failed       []string             // allowed accounts whose repositories are not known completely now
	Others       []string             // some accounts that are not allowed
}

// Repositories in which the app is installed. Strangers who install it cost nothing but a look at their name, and a problem with
// one account does not hide the others.
//
// @relation(REV-085, REV-906, scope=function)
func (a *App) Repositories(ctx context.Context) (Reachable, error) {
	found := Reachable{map[string]Installed{}, []string{}, []string{}}
	missing := maps.Clone(a.accounts)
	for page := 1; page <= maxPages; page++ {
		var all []installation
		if err := a.call(ctx, http.MethodGet, fmt.Sprintf("/app/installations?per_page=100&page=%d", page), "", nil, &all); err != nil {
			return Reachable{}, err
		}
		for _, one := range all {
			if !a.allows(one.Account.Login) {
				if one.SuspendedAt == nil && len(found.Others) < maxOthers && repository.Valid(one.Account.Login+"/x") {
					found.Others = append(found.Others, one.Account.Login)
				}
				continue
			}
			delete(missing, strings.ToLower(one.Account.Login))
			if one.SuspendedAt != nil {
				continue
			}
			if err := a.addInstallation(ctx, one, found.Repositories); err != nil {
				if ctx.Err() != nil {
					return Reachable{}, err
				}
				slog.Error("the repositories of an account are not known completely", "account", one.Account.Login, "error", err)
				found.Failed = append(found.Failed, one.Account.Login)
			}
		}
		if len(all) < 100 || len(missing) == 0 {
			return found, nil
		}
	}
	slog.Error("the GitHub App has too many installations to find all accounts")
	found.Failed = append(found.Failed, slices.Sorted(maps.Keys(missing))...)
	return found, nil
}

func (a *App) addInstallation(ctx context.Context, one installation, found map[string]Installed) error {
	rights := Permissions{"metadata": "read"}
	token, err := a.issue(ctx, one.ID, map[string]any{"permissions": rights}, rights)
	if err != nil {
		return err
	}
	return a.addRepositories(ctx, token, found)
}

func (a *App) addRepositories(ctx context.Context, token Token, found map[string]Installed) error {
	for page := 1; page <= maxPages; page++ {
		var answer struct {
			Repositories []struct {
				ID            int64  `json:"id"`
				FullName      string `json:"full_name"`
				DefaultBranch string `json:"default_branch"`
			}
		}
		path := fmt.Sprintf("/installation/repositories?per_page=100&page=%d", page)
		if err := a.call(ctx, http.MethodGet, path, token.Secret, nil, &answer); err != nil {
			return err
		}
		for _, one := range answer.Repositories {
			if repository.Valid(one.FullName) {
				found[one.FullName] = Installed{one.ID, one.DefaultBranch}
			}
		}
		if len(answer.Repositories) < 100 {
			return nil
		}
	}
	return &Error{Text: "an installation has too many repositories"}
}

// call uses the proof of the app if there is no token.
func (a *App) call(ctx context.Context, method, path, token string, body, answer any) error {
	if token == "" {
		var err error
		if token, err = a.proof(); err != nil {
			return err
		}
	}
	return ask(ctx, a.client, method, a.api+path, token, body, answer)
}

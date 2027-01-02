package rights

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/money"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
)

// Levels of a right. Write includes Read.
const (
	NoAccess = "none"
	Read     = "read"
	Write    = "write"
)

// What a token can have at most.
const (
	MaxDays   = 366
	MaxName   = 60
	MaxBudget = 10_000 // dollars per month
)

// What tells people, and programs that search for leaked tokens, what this is.
const mark = "clawdigger_"

var secretPattern = regexp.MustCompile(`^` + mark + `([0-9a-f]{16})_[A-Za-z0-9_-]{43}$`)

// ErrNoToken is the answer for every token that does not hold, whatever the reason is.
var ErrNoToken = errors.New("this access token does not hold")

// ErrWish means that a token cannot have these rights, or this name or end.
var ErrWish = errors.New("an access token cannot be like this")

// Creator is a person who has signed in. Number is that of the account on the platform, 0: signed in with the password.
type Creator struct {
	Name   string
	Number int64
}

// Tokens are for programs. Everybody who may sign in to the web page creates and manages their own.
//
// @relation(REV-095, REV-130, scope=class)
type Tokens struct {
	settings config.Settings
	people   People
	store    *store.Store
	now      func() time.Time
}

// NewTokens for the settings of this installation.
func NewTokens(settings config.Settings, s *store.Store, now func() time.Time) Tokens {
	return Tokens{settings: settings, people: People{s}, store: s, now: now}
}

// Create a token. Nobody can see the secret again later.
func (t Tokens) Create(ctx context.Context, creator Creator, name string, rights store.Rights, days int) (token store.Token, secret string, err error) {
	if !t.MaySignIn(ctx, creator) {
		return store.Token{}, "", ErrNoToken
	}
	if days < 1 || days > MaxDays || !isPossible(name, rights) {
		return store.Token{}, "", ErrWish
	}
	random := make([]byte, 8+32)
	if _, err := rand.Read(random); err != nil {
		return store.Token{}, "", err
	}
	now := t.now()
	token = store.Token{ID: hex.EncodeToString(random[:8]), Name: name, Creator: creator.Name, CreatorNumber: creator.Number,
		Created: now, Until: now.AddDate(0, 0, days), Rights: rights}
	secret = mark + token.ID + "_" + base64.RawURLEncoding.EncodeToString(random[8:])
	return token, secret, t.store.AddToken(ctx, token, sha256.Sum256([]byte(secret)))
}

// Levels that a token can have for the API and for the MCP server.
var Levels = []string{NoAccess, Read, Write}

// IsName says whether a token can have this name.
func IsName(name string) bool {
	return name != "" && name == strings.TrimSpace(name) && utf8.ValidString(name) && utf8.RuneCountInString(name) <= MaxName &&
		!strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) })
}

func isPossible(name string, rights store.Rights) bool {
	return IsName(name) && slices.Contains(Levels, rights.API) && slices.Contains(Levels, rights.MCP) && (rights.API != NoAccess || rights.MCP != NoAccess) &&
		rights.Budget >= 0 && rights.Budget <= MaxBudget*money.Dollar && rights.Everywhere == (len(rights.Repositories) == 0)
}

// Change the name and the rights of a token of this person. The end stays.
//
// @relation(REV-098, scope=function)
func (t Tokens) Change(ctx context.Context, creator Creator, id, name string, rights store.Rights) error {
	if _, err := t.of(ctx, creator, id); err != nil {
		return err
	}
	if !isPossible(name, rights) {
		return ErrWish
	}
	return t.store.ChangeToken(ctx, id, name, rights)
}

// Revoke a token of this person.
func (t Tokens) Revoke(ctx context.Context, creator Creator, id string) error {
	if _, err := t.of(ctx, creator, id); err != nil {
		return err
	}
	return t.store.RevokeToken(ctx, id)
}

// of gives a token only to the person who has created it. For everybody else, there is none.
func (t Tokens) of(ctx context.Context, creator Creator, id string) (store.Token, error) {
	if !t.MaySignIn(ctx, creator) {
		return store.Token{}, ErrNoToken
	}
	token, _, err := t.store.Token(ctx, id)
	if errors.Is(err, store.ErrUnknown) || err == nil && !creator.owns(token) {
		return store.Token{}, ErrNoToken
	}
	return token, err
}

// Of a person, the newest first.
func (t Tokens) Of(ctx context.Context, creator Creator) ([]store.Token, error) {
	if !t.MaySignIn(ctx, creator) {
		return nil, ErrNoToken
	}
	return t.store.TokensOf(ctx, creator.Name, creator.Number)
}

// owns: an account can change its name, and somebody else can then take the old one.
func (c Creator) owns(token store.Token) bool {
	return c.Number == token.CreatorNumber && (c.Number != 0 || c.Name == token.Creator)
}

// Find the token that has this secret and holds now. Otherwise the answer is always ErrNoToken.
func (t Tokens) Find(ctx context.Context, secret string) (store.Token, error) {
	parts := secretPattern.FindStringSubmatch(secret)
	if parts == nil {
		return store.Token{}, ErrNoToken
	}
	token, hash, err := t.store.Token(ctx, parts[1])
	if errors.Is(err, store.ErrUnknown) {
		return store.Token{}, ErrNoToken
	} else if err != nil {
		return store.Token{}, err
	}
	given := sha256.Sum256([]byte(secret))
	if subtle.ConstantTimeCompare(given[:], hash) != 1 || !t.holds(ctx, token) {
		return store.Token{}, ErrNoToken
	}
	return token, nil
}

// ByID gives a token that holds now, for what it has asked for before.
func (t Tokens) ByID(ctx context.Context, id string) (store.Token, error) {
	token, _, err := t.store.Token(ctx, id)
	if errors.Is(err, store.ErrUnknown) || err == nil && !t.holds(ctx, token) {
		return store.Token{}, ErrNoToken
	}
	return token, err
}

// holds: it has not ended, and its creator could still sign in to the web page.
func (t Tokens) holds(ctx context.Context, token store.Token) bool {
	return t.now().Before(token.Until) && t.MaySignIn(ctx, Creator{token.Creator, token.CreatorNumber})
}

// MaySignIn says whether this person could sign in to the web page now.
func (t Tokens) MaySignIn(ctx context.Context, creator Creator) bool {
	if creator.Number != 0 {
		ways := t.settings.GitHubSignIn
		return ways != nil && t.people.IsStillListed(ctx, ways.Accounts, creator.Number, creator.Name)
	}
	return t.settings.Password != nil && creator.Name != "" && t.settings.Password.Name == creator.Name
}

// MaySee says whether a token gets anything about this repository.
func MaySee(token store.Token, repository int64) bool {
	return token.Everywhere || slices.Contains(token.Repositories, repository)
}

// The two ways on which programs reach this service.
const (
	API = "api"
	MCP = "mcp"
)

// Level of a token on one way. An unknown way gives nothing.
func Level(token store.Token, way string) string {
	switch way {
	case API:
		return token.API
	case MCP:
		return token.MCP
	}
	return NoAccess
}

// BudgetName is the name of the window for the budget of a token.
const BudgetName = "budget of the access token"

// Budget of a token, for the limits. It is as hard as a limit of the server can be, and its month is the same.
//
// @relation(REV-100, scope=function)
func Budget(token store.Token, monthStartsOn int) store.Budget {
	return store.Budget{Name: BudgetName, Limit: store.Limit{Amount: token.Budget, Hard: true}, MonthStartsOn: monthStartsOn, Payer: token.ID}
}

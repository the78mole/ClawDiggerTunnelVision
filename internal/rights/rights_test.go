package rights

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/control"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
)

const url = "https://github.com"

var noon = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

func open(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// @relation(REV-058, REV-125, scope=function)
func TestNameBelongsToItsFirstAccount(t *testing.T) {
	ctx, people := t.Context(), People{open(t)}
	listed := []config.Account{{Name: "mole"}, {Number: 9}}
	if people.IsStillListed(ctx, listed, 7, "mole") {
		t.Error("only reading gives away a name")
	}
	for _, one := range []struct {
		number int64
		login  string
		want   bool
	}{{7, "Mole", true}, {8, "mole", false}, {7, "mole", true}, {9, "anybody", true}, {7, "new-name", false}, {0, "mole", false}, {5, "", false}} {
		if got := people.IsListed(ctx, listed, one.number, one.login); got != one.want {
			t.Errorf("%+v: %v", one, got)
		}
		if got := people.IsStillListed(ctx, listed, one.number, one.login); got != one.want {
			t.Errorf("still %+v: %v", one, got)
		}
	}
	_ = people.Store.Close()
	if people.IsListed(ctx, listed, 7, "mole") || people.IsStillListed(ctx, listed, 7, "mole") {
		t.Error("let in although nobody knows whose name it is")
	}
}

// @relation(REV-125, scope=function)
func TestBlockStaysAfterANewName(t *testing.T) {
	ctx, people := t.Context(), People{open(t)}
	listed := []config.Account{{Name: "troll"}, {Number: 9}, {Name: "renovate[bot]"}}
	if people.IsBlocked(ctx, listed, 7, "new-name") {
		t.Error("blocked without a reason")
	}
	if !people.IsBlocked(ctx, listed, 7, "Troll") || !people.IsBlocked(ctx, listed, 7, "new-name") {
		t.Error("a new name ends the block")
	}
	if !people.IsBlocked(ctx, listed, 9, "x") || !people.IsBlocked(ctx, listed, 0, "troll") || !people.IsBlocked(ctx, listed, 3, "renovate[bot]") {
		t.Error("not blocked")
	}
	if _, err := people.Store.FirstAccount(ctx, "troll", 12); err != nil { // was let in under this name before
		t.Fatal(err)
	}
	if !people.IsBlocked(ctx, listed, 12, "other") || people.IsBlocked(ctx, listed, 13, "other") || people.IsBlocked(ctx, listed, 0, "other") {
		t.Error("the earlier owner of the name")
	}
	_ = people.Store.Close()
	if !people.IsBlocked(ctx, listed, 13, "other") {
		t.Error("nobody knows whether it is blocked, but it counts as not blocked")
	}
}

// @relation(REV-086, scope=function)
func TestRepositories(t *testing.T) {
	ctx, s := t.Context(), open(t)
	r := NewRepositories(config.Settings{URL: url, Repositories: []string{"a/Fixed", "a/quiet"}, Publish: []string{"a/Fixed"}}, s)
	installed := []platform.Installed{{Number: 1, Name: "a/fixed"}, {Number: 2, Name: "a/on"}, {Number: 3, Name: "a/silent"}, {Number: 4, Name: "a/off"}, {Number: 5, Name: "a/never"}}
	if err := s.KeepInstalled(ctx, url, installed, noon); err != nil {
		t.Fatal(err)
	}
	id := func(name string) int64 {
		known, err := s.Known(ctx, url, name)
		if err != nil {
			t.Fatal(name, err)
		}
		return known.ID
	}
	if err := errors.Join(s.Activate(ctx, id("a/on"), store.Publish), s.Activate(ctx, id("a/silent"), store.Quiet), s.Activate(ctx, id("a/off"), store.Publish),
		s.Deactivate(ctx, id("a/off"), noon), s.Activate(ctx, id("a/fixed"), store.Quiet)); err != nil {
		t.Fatal(err)
	}
	if active, err := r.Active(ctx); err != nil || !reflect.DeepEqual(active, []string{"a/Fixed", "a/quiet", "a/on", "a/silent"}) {
		t.Error(active, err)
	}
	for name, want := range map[string]struct {
		publishes bool
		access    control.Access
	}{"a/Fixed": {true, control.Full}, "a/quiet": {false, control.Full}, "a/ON": {true, control.Full}, "a/silent": {false, control.Full},
		"a/off": {false, control.None}, "a/never": {false, control.None}, "a/unknown": {false, control.None}} {
		if access, err := r.Access(ctx, name); access != want.access || err != nil {
			t.Error(name, access, err)
		}
		if publishes, err := r.Publishes(ctx, name); publishes != want.publishes || err != nil {
			t.Error(name, publishes, err)
		}
	}
	// What has begun is finished, however long it takes.
	job, _, err := s.Add(ctx, store.Order{Repository: id("a/on"), Number: 1, Head: "x", Ready: noon}, noon)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := s.Claim(ctx, noon, time.Hour)
	if err != nil || claimed == nil || claimed.Job != job {
		t.Fatal(claimed, err)
	}
	access := func(want control.Access) {
		t.Helper()
		if got, err := r.Access(ctx, "a/on"); got != want || err != nil {
			t.Error(got, err)
		}
	}
	_ = s.Deactivate(ctx, id("a/on"), noon)
	access(control.Ending)
	if err := s.Ordered(ctx, claimed.Lease, store.Batch{ID: "b", Job: job, Model: "m"}, 1, store.Place{}, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	_ = s.Finish(ctx, claimed.Lease, "failed", "x")
	access(control.Ending) // the cost of the batch is not known yet
	_ = s.Settle(ctx, store.Batch{ID: "b", Job: job, Model: "m"}, store.Used{}, 0, noon)
	access(control.None)
	// Somebody else takes over the name, and gets nothing of it.
	_ = s.Activate(ctx, id("a/on"), store.Publish)
	if err := s.KeepInstalled(ctx, url, []platform.Installed{{Number: 99, Name: "a/on"}}, noon); err != nil {
		t.Fatal(err)
	}
	access(control.None)
	_ = s.Close()
	if publishes, err := r.Publishes(ctx, "a/on"); publishes || err == nil {
		t.Error("writes although nobody knows whether that is wanted")
	}
	if got, err := r.Access(ctx, "a/silent"); got != control.None || err == nil {
		t.Error("access although nobody knows", got)
	}
}

func TestTokens(t *testing.T) {
	ctx, s, now := t.Context(), open(t), noon
	settings := config.Settings{Password: &config.PasswordSignIn{Name: "admin"}, GitHubSignIn: &config.GitHubSignIn{Accounts: []config.Account{{Name: "mole"}, {Number: 9}}}}
	tokens := NewTokens(settings, s, func() time.Time { return now })
	good := store.Rights{API: Write, MCP: NoAccess, Everywhere: true, Budget: store.Dollar}
	admin, mole := Creator{"admin", 0}, Creator{"mole", 7}
	token, secret, err := tokens.Create(ctx, admin, "backup", good, 90)
	if err != nil || len(secret) != len("clawdigger_")+16+1+43 {
		t.Fatal(secret, err)
	}
	if found, err := tokens.Find(ctx, secret); err != nil || found.ID != token.ID || !reflect.DeepEqual(found.Rights, good) {
		t.Errorf("%+v %v", found, err)
	}
	flipped := secret[:len(secret)-2] + "xx"
	if flipped == secret {
		flipped = secret[:len(secret)-2] + "yy"
	}
	for _, wrong := range []string{"", "x", flipped, secret + "x", strings.ToUpper(secret), " " + secret, secret + "\n", strings.Replace(secret, token.ID, "0123456789abcdef", 1)} {
		if _, err := tokens.Find(ctx, wrong); !errors.Is(err, ErrNoToken) {
			t.Errorf("%q: %v", wrong, err)
		}
	}
	// Only who may sign in gets one, and only the same person sees it.
	for _, who := range []Creator{mole, {"", 0}, {"other", 0}, {"mole", 0}} {
		if _, _, err := tokens.Create(ctx, who, "x", good, 1); !errors.Is(err, ErrNoToken) {
			t.Error(who, err)
		}
	}
	if !(People{s}).IsListed(ctx, settings.GitHubSignIn.Accounts, 7, "mole") {
		t.Fatal("cannot sign in")
	}
	if err := tokens.Change(ctx, mole, token.ID, "x", good); !errors.Is(err, ErrNoToken) {
		t.Error("a token of somebody else", err)
	}
	if err := tokens.Revoke(ctx, mole, token.ID); !errors.Is(err, ErrNoToken) {
		t.Error(err)
	}
	own, second, err := tokens.Create(ctx, mole, "x", good, 1)
	if err != nil {
		t.Fatal(err)
	}
	if all, err := tokens.Of(ctx, Creator{"new-name", 9}); err != nil || len(all) != 0 {
		t.Error(all, err)
	}
	if all, err := tokens.Of(ctx, mole); err != nil || len(all) != 1 || all[0].ID != own.ID {
		t.Error(all, err)
	}
	less := store.Rights{API: NoAccess, MCP: Read, Everywhere: true}
	if err := tokens.Change(ctx, admin, token.ID, "less", less); err != nil {
		t.Fatal(err)
	}
	if found, err := tokens.Find(ctx, secret); err != nil || found.Name != "less" || !reflect.DeepEqual(found.Rights, less) || Level(found, API) != NoAccess ||
		Level(found, MCP) != Read || Level(found, "other") != NoAccess {
		t.Errorf("%+v %v", found, err)
	}
	// All reasons have the same answer.
	now = noon.AddDate(0, 0, 1)
	if _, err := tokens.Find(ctx, second); !errors.Is(err, ErrNoToken) {
		t.Error("holds after its end", err)
	}
	settings.Password.Name = "somebody-else"
	if _, err := tokens.Find(ctx, secret); !errors.Is(err, ErrNoToken) {
		t.Error("holds although its creator may not sign in", err)
	}
	if _, err := tokens.ByID(ctx, token.ID); !errors.Is(err, ErrNoToken) {
		t.Error(err)
	}
	settings.Password.Name = "admin"
	if err := tokens.Revoke(ctx, admin, token.ID); err != nil {
		t.Error(err)
	}
	if _, err := tokens.Find(ctx, secret); !errors.Is(err, ErrNoToken) {
		t.Error("holds after it was revoked", err)
	}
}

func TestWishes(t *testing.T) {
	tokens := NewTokens(config.Settings{Password: &config.PasswordSignIn{Name: "admin"}}, open(t), func() time.Time { return noon })
	good := store.Rights{API: Read, MCP: NoAccess, Everywhere: true}
	with := func(change func(*store.Rights)) store.Rights { r := good; change(&r); return r }
	for _, one := range []struct {
		name   string
		rights store.Rights
		days   int
	}{
		{"", good, 1}, {" x", good, 1}, {"a\nb", good, 1}, {"\xff", good, 1}, {strings.Repeat("ä", 61), good, 1}, {"x", good, 0}, {"x", good, 367}, {"x", good, -1},
		{"x", store.Rights{Everywhere: true}, 1}, {"x", with(func(r *store.Rights) { r.API = "admin" }), 1}, {"x", with(func(r *store.Rights) { r.API = NoAccess }), 1},
		{"x", with(func(r *store.Rights) { r.Budget = -1 }), 1}, {"x", with(func(r *store.Rights) { r.Budget = MaxBudget*store.Dollar + 1 }), 1},
		{"x", with(func(r *store.Rights) { r.Everywhere = false }), 1}, {"x", with(func(r *store.Rights) { r.Repositories = []int64{1} }), 1},
	} {
		if _, _, err := tokens.Create(t.Context(), Creator{"admin", 0}, one.name, one.rights, one.days); !errors.Is(err, ErrWish) {
			t.Errorf("%+v: %v", one, err)
		}
	}
	if _, _, err := tokens.Create(t.Context(), Creator{"admin", 0}, strings.Repeat("ä", 60), good, 366); err != nil {
		t.Error(err)
	}
}

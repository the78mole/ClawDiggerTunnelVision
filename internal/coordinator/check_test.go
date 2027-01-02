package coordinator

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/claude"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/github"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
)

// guarded keys, of which some are refused, by "repository purpose".
type guarded struct {
	keyring
	refused map[string]error
	name    error
}

func (g guarded) Name(context.Context) (string, error) { return "digger[bot]", g.name }

func (g guarded) Token(_ context.Context, repository, purpose string) (string, error) {
	return "t", g.refused[repository+" "+purpose]
}

func TestCheck(t *testing.T) {
	settings := config.Settings{URL: "https://github.com", Repositories: []string{"a/b", "a/quiet"}, Publish: []string{"a/b"}}
	settings.Checkers = filepath.Join(t.TempDir(), "x.sock")
	listener, err := net.Listen("unix", settings.Checkers)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	silent := settings
	silent.Checkers += "x"
	settings.Accounts = []string{"a"}
	both := keyring{found: []platform.Installed{{Number: 1, Name: "A/b"}, {Number: 2, Name: "a/quiet"}}}
	status := func(number int) error { return &github.Error{Status: number, Text: "no"} }
	for name, one := range map[string]struct {
		keys     guarded
		model    int
		fails    bool
		has, not []string
	}{
		"right":         {guarded{keyring: both}, 404, false, []string{"GitHub App digger[bot]", "ok:       a/b: write reviews", "ok:       API key", "ok:       containers"}, []string{"a/quiet: write", "FAILED", "note", "/permissions"}},
		"wrong key":     {guarded{keyring: both, name: status(401)}, 404, true, []string{"install.sh app"}, []string{"ok:"}},
		"not installed": {guarded{keyring: both, refused: map[string]error{"a/b read": status(404)}}, 404, true, []string{"a/b: the app is not installed", "/apps/digger/installations/new", "a/quiet: read"}, []string{"a/b: write"}},
		"optional":      {guarded{keyring: both, refused: map[string]error{"a/b check": status(422)}}, 404, false, []string{"optional: a/b: cannot show the state", "/apps/digger/permissions"}, []string{"FAILED"}},
		"needed":        {guarded{keyring: both, refused: map[string]error{"a/b comment": status(422)}}, 404, true, []string{"FAILED:   a/b: cannot write reviews"}, nil},
		"down":          {guarded{keyring: both, refused: map[string]error{"a/b read": errors.New("the broker does not answer")}}, 404, true, []string{"does not answer"}, nil},
		"model":         {guarded{keyring: both}, 401, true, []string{"FAILED:   API key", "install.sh keys"}, nil},
		"no analysers":  {guarded{keyring: both}, 404, true, []string{"FAILED:   these containers do not answer: checkers."}, nil},
		"more":          {guarded{keyring: keyring{found: append([]platform.Installed{{Number: 3, Name: "x/y"}}, both.found...)}}, 400, false, []string{"1 other repositories"}, nil},
		"accounts": {guarded{keyring: keyring{both.found, []string{"Unclear"}, []string{"stranger"}}}, 404, false,
			[]string{"no complete answer about these accounts, see the log of the broker: Unclear", "left out: stranger. To allow them: deploy/install.sh accounts", "reaches no repository of org. Install it there", "/apps/digger/installations/new"}, []string{"FAILED", "repository of a.", "repository of unclear"}},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"error":{"type":"x","message":"y"}}`, one.model)
		}))
		var out strings.Builder
		about := settings
		if name == "no analysers" {
			about = silent
		} else if name == "accounts" {
			about.Accounts = []string{"a", "org", "unclear"}
		}
		err := Check(t.Context(), about, one.keys, &claude.Client{URL: server.URL, HTTP: server.Client()}, &out)
		server.Close()
		if errors.Is(err, ErrCheck) != one.fails {
			t.Error(name, err)
		}
		for _, text := range one.has {
			if !strings.Contains(out.String(), text) {
				t.Errorf("%s lacks %q:\n%s", name, text, out.String())
			}
		}
		for _, text := range one.not {
			if strings.Contains(out.String(), text) {
				t.Errorf("%s has %q:\n%s", name, text, out.String())
			}
		}
		if err := CanRead(t.Context(), settings, one.keys); (err != nil) != (name == "not installed" || name == "down") {
			t.Error(name, err)
		}
	}
}

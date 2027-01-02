package intake

import (
	"errors"
	"reflect"
	"testing"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/github"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
)

// chosen is a repository that a person has activated on the web page.
func chosen(t *testing.T, choice string) *world {
	t.Helper()
	w := newWorld(t, "")
	w.intake.settings.Repositories, w.intake.settings.Publish = nil, nil
	w.intake = New(w.intake.settings, w, w.store, w.intake.now)
	w.files = map[string]string{}
	if err := w.store.KeepInstalled(t.Context(), w.intake.settings.URL, []platform.Installed{{Number: w.number, Name: "a/b"}}, w.now); err != nil {
		t.Fatal(err)
	}
	if err := w.store.Activate(t.Context(), 1, choice); err != nil {
		t.Fatal(err)
	}
	return w
}

// setup looks once more, and compares what is known then.
func (w *world) setup(want store.Setup, offered int) {
	w.t.Helper()
	w.now = w.now.Add(setupAge)
	w.intake.Poll(w.t.Context())
	got, err := w.store.Setup(w.t.Context(), 1)
	if err != nil || got == nil || !reflect.DeepEqual(*got, want) || len(w.offered) != offered {
		w.t.Errorf("%+v %v, %v proposed", got, err, w.offered)
	}
}

const pull = "https://github.com/a/b/pull/9"

// @relation(REV-087, scope=function)
func TestProposesASettingsFileOnce(t *testing.T) {
	w := chosen(t, store.Publish)
	w.setup(store.Setup{Pull: pull}, 1)
	w.setup(store.Setup{Pull: pull}, 1)
	if w.offered[0] != "a/b .clawdigger.yml clawdigger/settings" {
		t.Error(w.offered)
	}
	w.files[".clawdigger.yml"] = "language: German\nnew: 1\n"
	w.setup(store.Setup{Exists: true, File: ".clawdigger.yml", Unknown: unknown(t, w.files[".clawdigger.yml"])}, 1)
	w.files[".clawdigger.yml"] = "["
	w.files[".clawdigger/config.yml"] = ""
	w.setup(store.Setup{Exists: true, File: ".clawdigger.yml", Overruled: ".clawdigger/config.yml"}, 1)
	w.files = map[string]string{} // somebody has decided that
	w.setup(store.Setup{Removed: true}, 1)
	w.setup(store.Setup{Removed: true}, 1)

	w = chosen(t, store.Publish)
	w.files[".clawdigger/config.yml"] = ""
	w.setup(store.Setup{Exists: true, File: ".clawdigger/config.yml"}, 0)
}

func unknown(t *testing.T, text string) []config.Unknown {
	t.Helper()
	found, err := config.Settings{}.ForRepository(".clawdigger.yml", text)
	if err != nil || len(found.Unknown) != 1 {
		t.Fatal(found.Unknown, err)
	}
	return found.Unknown
}

// @relation(REV-087, scope=function)
func TestProposesNothingWithoutTheRight(t *testing.T) {
	w := chosen(t, store.Quiet)
	w.setup(store.Setup{}, 0)

	w = newWorld(t, "") // named in the settings of the service
	w.files = map[string]string{}
	w.setup(store.Setup{}, 0)

	w = chosen(t, store.Publish)
	w.fail = map[string]error{"ProposeFile": &github.Error{Status: 403, Text: "no right"}}
	w.setup(store.Setup{Refused: w.fail["ProposeFile"].Error()}, 1)
	w.fail = nil // somebody has given it
	w.setup(store.Setup{Pull: pull}, 2)

	for _, problem := range []error{&github.Error{Status: 502}, &github.Error{Status: 429}, errors.New("no answer")} { // these can pass
		w = chosen(t, store.Publish)
		w.fail = map[string]error{"ProposeFile": problem}
		w.now = w.now.Add(setupAge)
		w.intake.Poll(t.Context())
		if got, err := w.store.Setup(t.Context(), 1); got != nil || err != nil {
			t.Error(got, err)
		}
	}
}

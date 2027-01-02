// Package cases has small repositories, with what the last version in Python has found in them. They are fixed examples. Nothing but
// tests uses it.
package cases

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/recipe"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/texts"
)

// View of a repository. The numbers are commits of its recipe.
type View struct {
	Base, Since  *int
	Head         int
	Ignore, Only []string
}

// Settings of the checks.
type Settings struct {
	NeedParent []string `json:"need_parent"`
	Names      [][]string
	Every      bool
	Limits     []int
	Language   string
}

// StatusNames or nil.
func (s Settings) StatusNames() *config.StatusNames {
	if s.Names == nil {
		return nil
	}
	return &config.StatusNames{Proposed: s.Names[0], Agreed: s.Names[1], Implemented: s.Names[2], Verified: s.Names[3]}
}

// ScopeLimits for the markers.
func (s Settings) ScopeLimits() config.ScopeLimits {
	return config.ScopeLimits{MaxUIDs: s.Limits[0], MaxPlaces: s.Limits[1], LongFunction: s.Limits[2], MinBlock: s.Limits[3], MinShare: s.Limits[4]}
}

// Texts in the language of the settings.
func (s Settings) Texts() texts.Texts { return texts.New(s.Language, nil) }

// Told is what has to be found.
type Told struct {
	Problems, Tree, Status, Scopes, Sizes, Usages string
	Trees, Error                                  bool
}

// Each view of each repository.
func Each(t *testing.T, file string, do func(t *testing.T, s *snapshot.Snapshot, settings Settings, told Told)) {
	t.Helper()
	for i, one := range recipe.Cases[[]struct {
		Recipe []recipe.Commit
		Cases  []struct {
			View     View
			Settings Settings
			Told     Told
		}
	}](t, file) {
		folder, names := recipe.Build(t, one.Recipe)
		for k, given := range one.Cases {
			t.Run(fmt.Sprintf("%d-%d", i, k), func(t *testing.T) { do(t, Open(t, folder, names, given.View), given.Settings, given.Told) })
		}
	}
}

// Open a view.
func Open(t *testing.T, folder string, names []string, which View) *snapshot.Snapshot {
	t.Helper()
	options := snapshot.Options{Ignore: which.Ignore, Only: which.Only}
	if which.Since != nil {
		options.Since = names[*which.Since]
	}
	var s *snapshot.Snapshot
	var err error
	if which.Base == nil {
		s, err = snapshot.Whole(t.Context(), folder, names[which.Head], options)
	} else {
		s, err = snapshot.Open(t.Context(), folder, names[*which.Base], names[which.Head], options)
	}
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Same compares a list with what the case has of it: everything or a hash.
func Same(t *testing.T, what string, lines []string, want string) {
	t.Helper()
	text := strings.Join(lines, "\n")
	got := text
	if utf8.RuneCountInString(text) > 400 {
		got = fmt.Sprintf("%d %x", len(text), sha256.Sum256([]byte(text)))
	}
	if got != want {
		t.Errorf("%s:\n%.3000s\ninstead of\n%s", what, text, want)
	}
}

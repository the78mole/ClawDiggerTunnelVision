package review

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/described"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/kicad"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

const (
	// maxChange is the number of characters of the change that the small model reads. More would cost five times as much per token.
	maxChange = 250_000
	maxParts  = 8
)

// Described is a change in words for the people who review it. The package described has what others read of it.
type Described struct {
	Summary string           `json:"summary"`
	Parts   []described.Part `json:"parts"`
	Cut     bool             `json:"cut"` // whether it covers only the first part of the change
	Model   string           `json:"model"`
	Dollars float64          `json:"dollars"`
	Usage   Usage            `json:"usage"`
}

// Guide asks a small model for the reviewer's guide: what the change does and in which order to read it. marker must be unknown to
// the author of the pull request.
//
// @relation(REV-006, scope=function)
func Guide(ctx context.Context, m *Model, change *kicad.Change, description, language, marker string) (*Described, error) {
	diff, err := change.Snapshot.Diff(Context)
	if err != nil {
		return nil, err
	}
	text, title := strings.Join(append(slices.Clone(change.Lines), diff), "\n"), "change"
	part := characters.First(text, maxChange)
	cut := len(part) < len(text)
	if cut {
		title += ", only the first part"
	}
	files := make([]string, len(change.TouchedFiles))
	for i, path := range change.TouchedFiles {
		files[i] = snapshot.Shown(path)
	}
	lines := append([]string{"--- " + marker + " description", cleanDescription(description), "--- " + marker + " changed files"}, files...)
	lines = append(lines, "--- "+marker+" "+title, part, "--- "+marker+" end")
	guide := &Described{Cut: cut, Model: m.Name}
	used, err := m.ask(ctx, prompt("guide-system", "marker", marker), strings.Join(lines, "\n"),
		prompt("guide", "language", language, "parts", strconv.Itoa(maxParts)), []tool{}, guideSchema, func(data []byte) error { return readGuide(data, guide) })
	if err != nil {
		return nil, err
	}
	for i, one := range guide.Parts {
		guide.Parts[i].Files = slices.DeleteFunc(one.Files, func(path string) bool { return !slices.Contains(files, path) })
	}
	guide.Dollars, guide.Usage = used.Cost(m.Name), used
	return guide, nil
}

func readGuide(data []byte, to *Described) error {
	var found struct {
		Summary *string
		Parts   *[]struct {
			Title, Text *string
			Files       *[]string
		}
	}
	if err := json.Unmarshal(data, &found); err != nil {
		return err
	}
	if found.Summary == nil || found.Parts == nil {
		return errUnfit
	}
	to.Summary, to.Parts = *found.Summary, []described.Part{}
	for _, one := range (*found.Parts)[:min(len(*found.Parts), maxParts)] {
		if one.Title == nil || one.Text == nil || one.Files == nil {
			return fmt.Errorf("a part: %w", errUnfit)
		}
		to.Parts = append(to.Parts, described.Part{Title: *one.Title, Text: *one.Text, Files: *one.Files})
	}
	return nil
}

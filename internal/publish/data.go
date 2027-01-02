package publish

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/described"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/openssf"
)

// Finding of a review, as the engine writes it.
type Finding struct {
	Kind     string  `json:"kind"` // defect or clean_code
	Rule     string  `json:"rule"`
	Severity string  `json:"severity"`
	Path     string  `json:"path"`
	Line     int     `json:"line"` // 0: the file as a whole
	Title    string  `json:"title"`
	Text     string  `json:"text"`
	Analyser string  `json:"analyser"`
	Search   *int    `json:"search"` // 0: a fixed check, without the model
	Origin   *Origin `json:"origin"`
	Security bool    `json:"security"` // whether the model takes it for a security hole
}

// Origin is where an earlier review has found it.
type Origin struct {
	Job    int64  `json:"job"`
	Number *int   `json:"number"`
	Path   string `json:"path"`
	Line   int    `json:"line"`
}

func (f Finding) blocks() bool { return f.Kind == "defect" && f.Severity != "low" }

func (f Finding) isFixedCheck() bool { return f.Search != nil && *f.Search == 0 }

// stands says whether one of these reviews has brought it into the pull request.
func (f Finding) stands(standing []int64) bool {
	return f.Origin != nil && slices.Contains(standing, f.Origin.Job)
}

// mark names a finding by the review that found it and its place there. job and number are for a new one.
func (f Finding) mark(job int64, number int) string {
	if f.Origin != nil {
		if f.Origin.Number == nil {
			return ""
		}
		job, number = f.Origin.Job, *f.Origin.Number
	}
	return fmt.Sprintf(findingMark+"%d-%d -->", job, number)
}

// Fixed finding of an earlier review.
type Fixed struct {
	Finding Finding `json:"finding"`
	Reason  string  `json:"reason"`
}

// Report of an analyser.
type Report struct {
	Tool     string            `json:"tool"`
	Files    int               `json:"files"`
	State    string            `json:"state"`
	Messages []json.RawMessage `json:"messages"`
}

// What the engine writes.
type (
	Usage     = described.Usage
	Described = described.Guide
	Part      = described.Part
)

// Review as the engine writes it.
type Review struct {
	Head         string      `json:"head"`
	Base         string      `json:"base"`
	Since        string      `json:"since"`
	Model        string      `json:"model"`
	Cost         float64     `json:"cost"` // dollars
	Lines        int         `json:"reviewed_lines"`
	Usage        Usage       `json:"usage"`
	Findings     []Finding   `json:"findings"`
	Fixed        []Fixed     `json:"fixed"`
	Dropped      []Fixed     `json:"dropped"` // by the counter-check, or because there were too many
	Reports      []Report    `json:"reports"`
	Requirements []string    `json:"requirements"`
	Criteria     []Criterion `json:"criteria"`
	// Only for whole repositories.
	Parts   struct{ Done, Total int } `json:"parts"`
	LeftOut []string                  `json:"left_out"`
	Ended   string                    `json:"ended"` // why not all parts were reviewed
}

// Criterion of the OpenSSF.
type Criterion openssf.Criterion

// principle is the abbreviation of the one behind a clean code remark.
func (f Finding) principle() string { return config.PrincipleOf(f.Kind, f.Rule) }

func principlePage(name string, german bool) string {
	language := ""
	if german {
		language = "_de"
	}
	return home + "/blob/main/docs/clean-code" + language + ".md#" + strings.ToLower(name)
}

// PrinciplePage is the principle behind a clean code remark and the page that explains it, or empty.
func (f Finding) PrinciplePage(german bool) (name, address string) {
	if name = f.principle(); name != "" {
		address = principlePage(name, german)
	}
	return name, address
}

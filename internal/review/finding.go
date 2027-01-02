// Package review reviews a change with a language model: two searches for defects, one for clean code, then a counter-check.
// A small push gets one search for all of it. Reading the same files again in every pass is what costs most, whatever the size
// of the change. Fixed checks without the model add what they have found.
//
// A whole repository is reviewed in parts, see Split and Combine, and Guide describes a change for people.
//
// The content of the repository and every answer of the model are from strangers. Nothing here publishes anything.
package review

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/openssf"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/report"
)

// severities of a defect, the worst first.
var severities = []string{"critical", "high", "medium", "low"}

const (
	defect, cleanCode = "defect", "clean_code"
	none              = "none" // severity of a clean code remark
)

// Finding is a defect or a clean code remark.
type Finding struct {
	Kind     string `json:"kind"` // defect or clean_code
	Rule     string `json:"rule"`
	Severity string `json:"severity"` // none for clean code
	Path     string `json:"path"`     // as it can be shown, see snapshot.Shown
	Line     int    `json:"line"`     // 0: the file as a whole, which the change can have deleted
	Title    string `json:"title"`
	Text     string `json:"text"`
	Analyser string `json:"analyser"`
	Search   int    `json:"search"` // number of the search that found it, 0: a fixed check without the model
	// Origin is where an earlier review reported it. nil: this review found it.
	Origin *Origin `json:"origin"`
	// Key is what a fixed check calls it, the same in every language and on every line.
	Key      []string `json:"key"`
	Security bool     `json:"security"` // whether the model takes it for a security hole
}

// Origin of a finding. The coordinator writes it, and gets back what it has written.
type Origin struct {
	Job int64
	raw json.RawMessage
}

// MarshalJSON gives it back as it came.
func (o *Origin) MarshalJSON() ([]byte, error) { return o.raw, nil }

// UnmarshalJSON reads the job and keeps the rest.
func (o *Origin) UnmarshalJSON(data []byte) error {
	var found struct{ Job int64 }
	if err := json.Unmarshal(data, &found); err != nil {
		return err
	}
	o.Job, o.raw = found.Job, slices.Clone(data)
	return nil
}

// UnmarshalJSON also reads the findings of earlier versions, which do not have everything.
func (f *Finding) UnmarshalJSON(data []byte) error {
	type plain Finding
	found := plain{Search: 1, Key: []string{}}
	if err := json.Unmarshal(data, &found); err != nil {
		return err
	}
	if found.Key == nil {
		found.Key = []string{}
	}
	*f = Finding(found)
	return nil
}

// @relation(REV-110, scope=function)
func (f *Finding) blocks() bool {
	return f.Kind == defect && slices.Contains(severities[:3], f.Severity)
}

// named is the title, for a clean code remark with the principle in front.
func (f *Finding) named() string {
	if name := config.PrincipleOf(f.Kind, f.Rule); name != "" {
		return name + ": " + f.Title
	}
	return f.Title
}

// Noted is a finding that was dropped or is fixed, and why.
type Noted struct {
	Finding Finding `json:"finding"`
	Reason  string  `json:"reason"` // empty if a fixed check noticed that it is fixed
}

// Result of a review.
type Result struct {
	Model         string          `json:"model"`
	Base          string          `json:"base"`
	Head          string          `json:"head"`
	ReviewedLines int             `json:"reviewed_lines"`
	Reports       []report.Report `json:"reports"`
	Findings      []Finding       `json:"findings"`
	Dropped       []Noted         `json:"dropped"`
	Usage         Usage           `json:"usage"`
	Cost          float64         `json:"cost"`
	Requirements  []string        `json:"requirements"` // changed requirements with parents, children and code
	Since         string          `json:"since"`        // commit of the earlier review, if only the new part was read
	Fixed         []Noted         `json:"fixed"`        // findings of an earlier review that are not there any more
	// Criteria are only there for a whole repository.
	Criteria []openssf.Criterion `json:"criteria"`
}

func newResult(model, base, head string) *Result {
	return &Result{Model: model, Base: base, Head: head, Reports: []report.Report{}, Findings: []Finding{}, Dropped: []Noted{},
		Requirements: []string{}, Fixed: []Noted{}, Criteria: []openssf.Criterion{}}
}

// Verdict is decided here from the severities, never by the model.
func (r *Result) Verdict() string {
	if slices.ContainsFunc(r.Findings, func(one Finding) bool { return one.blocks() }) {
		return "open"
	}
	return "clear"
}

// MarshalJSON adds the verdict.
func (r *Result) MarshalJSON() ([]byte, error) {
	type plain Result
	return json.Marshal(struct {
		*plain
		Verdict string `json:"verdict"`
	}{(*plain)(r), r.Verdict()})
}

func (r *Result) drop(finding Finding, reason string) {
	r.Dropped = append(r.Dropped, Noted{finding, reason})
}

// sort puts the worst first. Those of the same severity stay in their order.
func (r *Result) sort() {
	place := func(one Finding) int {
		if at := slices.Index(severities, one.Severity); at >= 0 {
			return at
		}
		return len(severities)
	}
	slices.SortStableFunc(r.Findings, func(a, b Finding) int { return place(a) - place(b) })
}

// numbered is a list of findings for the model, which checks them against the code.
//
// @relation(REV-004, scope=function)
func numbered(found []Finding) string {
	if len(found) == 0 {
		return "[]"
	}
	var out strings.Builder
	for i, one := range found {
		out.WriteString(map[bool]string{true: "[\n {", false: ",\n {"}[i == 0])
		for _, field := range []struct{ name, value string }{
			{"number", strconv.Itoa(i + 1)}, {"kind", quoted(one.Kind)}, {"rule", quoted(one.Rule)}, {"severity", quoted(one.Severity)},
			{"path", quoted(one.Path)}, {"line", strconv.Itoa(one.Line)}, {"title", quoted(one.Title)}, {"text", quoted(one.Text)},
			{"analyser", quoted(one.Analyser)}, {"search", strconv.Itoa(one.Search)}, {"security", strconv.FormatBool(one.Security)},
		} {
			if field.name != "number" {
				out.WriteByte(',')
			}
			out.WriteString("\n  \"" + field.name + "\": " + field.value)
		}
		out.WriteString("\n }")
	}
	return out.String() + "\n]"
}

// quoted is a text in JSON, where everything that can be read stays as it is. encoding/json would escape more.
func quoted(text string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, one := range text {
		if at := strings.IndexRune("\"\\\n\r\t\b\f", one); at >= 0 {
			out.WriteString(`\` + `"\nrtbf`[at:at+1])
		} else if one < ' ' {
			fmt.Fprintf(&out, `\u%04x`, one)
		} else {
			out.WriteRune(one)
		}
	}
	return out.String() + `"`
}

// Two reviews have the same finding of a fixed check if one of these is the same.

// newKey: a document can break the same rule twice, so the file belongs to it. Code for a requirement can move.
func (f *Finding) newKey() string {
	path := f.Path
	if f.Rule == "unapproved" || f.Rule == "scope-places" {
		path = ""
	}
	return joined(append([]string{path}, f.Key...))
}

// The lines of a place in a title may have moved.
var places = regexp.MustCompile(`:\p{Nd}+`)

// oldKey is for reviews of earlier versions, which have no key.
func (f *Finding) oldKey() string {
	return joined([]string{"old", f.Rule, f.Path, places.ReplaceAllLiteralString(f.Title, "")})
}

// joined makes one text in which the borders of the parts stay clear.
func joined(parts []string) string {
	var out strings.Builder
	for _, one := range parts {
		out.WriteString(strconv.Itoa(len(one)) + ":" + one)
	}
	return out.String()
}

// Line numbers of the model can be anything that JSON allows.
const farAway = 1 << 31

// whole is a number of the model without a fraction.
type whole int

// UnmarshalJSON makes a number that no file has out of one that is too large.
func (w *whole) UnmarshalJSON(data []byte) error {
	value, err := strconv.ParseFloat(string(data), 64)
	if errors.Is(err, strconv.ErrRange) {
		err = nil
	}
	if err != nil || value != value { // not a number
		return errors.New("a whole number is missing")
	}
	value = max(-farAway, min(farAway, value))
	if *w = whole(value); float64(*w) != value {
		return errors.New("a number is not whole")
	}
	return nil
}

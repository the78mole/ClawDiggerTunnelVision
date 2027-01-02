package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/kicad"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/report"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/requirements"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/scopes"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
	translated "github.com/the78mole/ClawDiggerTunnelVision/internal/texts"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/usages"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/vulnerabilities"
)

const (
	maxRemarks = 5
	smallPush  = 400 // lines of the new part up to which one search is enough
)

// Order is everything that a review needs.
type Order struct {
	Snapshot    *snapshot.Snapshot
	Change      *kicad.Change // what Readable has given for the snapshot
	Settings    config.Review
	Model       *Model
	Description string // with the title
	// Marker separates foreign text in the prompts. It must be random and unknown to others.
	Marker string
	// Earlier are the open findings of the review before. They stay or are fixed, and after a push the searches only look at the
	// new part. Without LookAgain they all stay, because the commit is the same.
	Earlier   []Finding
	LookAgain bool
	Texts     translated.Texts
	Analyse   func(ctx context.Context, s *snapshot.Snapshot) ([]report.Report, error)
	Progress  func(Progress) error
	// Packages that are compared with lists. nil: they are not.
	Packages *vulnerabilities.Finder
}

// Progress is where a review is at the start of a step.
type Progress struct {
	Steps   []string `json:"steps"`
	Done    int      `json:"done"`    // so many of the steps
	Found   []string `json:"found"`   // titles of the candidates, and after the counter-check of the new findings
	Dropped []string `json:"dropped"` // titles
	Decided bool     `json:"decided"` // whether the counter-check is over
}

// stepsOf a review. The last one is not done here.
func stepsOf(searches int, clean bool) []string {
	steps := []string{"Static analysers"}
	switch searches {
	case 1:
		steps = append(steps, "Search for errors")
	case 2:
		if steps = append(steps, "Search line by line", "Search for errors in sequences"); clean {
			steps = append(steps, "Clean code")
		}
	}
	return append(steps, "Counter-check", "Write the guide and the result")
}

// Readable is the change as the model gets it, with schematics and boards in words if their rules are switched on.
func Readable(s *snapshot.Snapshot, settings *config.Review) (*kicad.Change, error) {
	if slices.Contains(settings.Rules, "kicad") {
		return kicad.Read(s)
	}
	return kicad.Undescribed(s)
}

// running is a review at work.
type running struct {
	Order
	result    *Result
	checked   *requirements.Result
	standing  []Finding // the earlier ones that the model has found
	touched   bool      // whether there is anything to search in
	omitted   []string  // deleted files whose content the model does not get
	steps     []string
	system    string
	material  string
	tools     []tool
	leftRules []string // of principles that are not selected
}

// Run the analysers and all passes. The result is there also with an error, for what it has cost. A ModelError means that a pass
// has failed.
//
// @relation(REV-056, scope=function)
func (o Order) Run(ctx context.Context) (*Result, error) {
	r := &running{Order: o, result: newResult(o.Model.Name, o.Snapshot.Base, o.Snapshot.Head), leftRules: leftOut(o.Settings.Principles)}
	r.result.Since = o.Snapshot.Since
	err := r.run(ctx)
	return r.result, err
}

func (r *running) run(ctx context.Context) error {
	s := r.Snapshot
	lines, err := r.Change.Size()
	if err != nil {
		return err
	}
	r.result.ReviewedLines = lines
	touched, err := s.TouchedFiles()
	if err != nil {
		return err
	}
	r.touched = len(touched) > 0
	// Without a new part, the push only took something back or touched files that do not count.
	searches := 0
	if r.touched {
		if searches = 2; s.Since != "" && lines <= smallPush {
			searches = 1
		}
	}
	r.steps = stepsOf(searches, r.Settings.CleanCode)
	if err := r.Progress(Progress{r.steps, 0, []string{}, []string{}, false}); err != nil {
		return err
	}
	reports, err := r.Analyse(ctx, s)
	if err != nil {
		return err
	}
	if r.Change.Report != nil {
		reports = append(reports, *r.Change.Report)
	}
	for _, one := range reports {
		r.result.Reports = append(r.result.Reports, shown(one))
	}
	if r.omitted, err = r.Change.Snapshot.OmittedFiles(Context); err != nil {
		return err
	}
	if len(r.omitted) > 0 {
		r.result.Reports = append(r.result.Reports, report.Report{Tool: report.Deleted, Files: len(r.omitted), State: report.LeftOut, Messages: []report.Message{}})
	}
	if r.checked, err = check(s, &r.Settings); err != nil {
		return err
	}
	problems := r.checked.Problems
	if len(s.Only) > 0 { // the errors belong to no part, see addFacts
		problems = nil
	}
	if s.Since != "" { // the errors in the requirements cost nothing, so they always cover the whole pull request
		all, err := check(s.WithoutSince(), &r.Settings)
		if err != nil {
			return err
		}
		problems = all.Problems
	}
	var known []Finding // by fixed checks
	for _, one := range r.Earlier {
		if one.Search == 0 {
			known = append(known, one)
		} else {
			r.standing = append(r.standing, one)
		}
	}
	if err := r.prepare(); err != nil {
		return err
	}
	if err := r.think(ctx, searches); err != nil {
		return err
	}
	if err := r.addChecks(ctx, problems, known); err != nil {
		return err
	}
	r.result.sort()
	r.result.Cost = r.result.Usage.Cost(r.Model.Name)
	return nil
}

// prepare the prompts that all passes share.
func (r *running) prepare() error {
	r.tools = toolsOf(r.Snapshot)
	material, err := r.change()
	if err != nil {
		return err
	}
	r.material = prompt("common", "marker", r.Marker) + "\n" + material
	parts := []string{rules("search", "severity")}
	if r.Settings.CleanCode {
		parts = append(parts, cleanCodeRules(r.Settings.Principles))
	}
	more, err := packs(r.Settings.Rules, r.Snapshot)
	if err != nil {
		return err
	}
	parts = append(parts, more...)
	if len(r.checked.Status) > 0 {
		parts = append(parts, rules("status"))
	}
	if len(r.checked.Scopes) > 0 {
		parts = append(parts, rules("scope"))
	}
	if more, err = ownRules(r.Settings.OwnRules, r.Snapshot); err != nil {
		return err
	}
	r.system = prompt("system") + strings.Join(append(parts, more...), "\n\n")
	return nil
}

// Context is the number of lines around a change that the model gets to read.
const Context = 5

// change is everything that the model gets to read about it. What comes from strangers stands between the markers.
//
// @relation(REV-018, scope=function)
func (r *running) change() (string, error) {
	used, err := usages.Find(r.Change.Snapshot)
	if err != nil {
		return "", err
	}
	diff, err := r.Change.Snapshot.Diff(Context)
	if err != nil {
		return "", err
	}
	if len(diff) > maxRequest { // before it is copied again and again
		return "", errTooLarge
	}
	var hints []string
	for _, one := range r.result.Reports {
		for _, m := range one.Messages {
			hints = append(hints, fmt.Sprintf("%s:%d %s %s: %s", m.Path, m.Line, m.Tool, m.Rule, m.Text))
		}
	}
	var earlier []string
	if len(r.standing) > 0 {
		earlier = []string{numbered(r.standing)}
	}
	parts := []string{}
	for _, one := range []struct {
		title  string
		lines  []string
		always bool
	}{
		{"description", []string{cleanDescription(r.Description)}, true},
		{"messages of static analysers on changed lines, and syntax errors of changed files", orNone(hints), true},
		{"places outside the changed lines that use changed names", orNone(usages.Text(used)), true},
		{"requirements", r.checked.Tree, false},
		{"status of requirements", r.checked.Status, false},
		{"scopes of @relation markers", r.checked.Scopes, false},
		{"findings of earlier reviews", earlier, false},
		{"changed files of KiCad, described by a program and left out in the diff", r.Change.Lines, false},
		{"deleted files whose content is left out in the diff, because the change is very large", shownAll(r.omitted), false},
		{"diff", []string{diff}, true},
		{"end", nil, true},
	} {
		if one.always || len(one.lines) > 0 {
			parts = append(append(parts, "--- "+r.Marker+" "+one.title), one.lines...)
		}
	}
	return strings.Join(parts, "\n"), nil
}

func shownAll(paths []string) []string {
	found := make([]string, len(paths))
	for i, path := range paths {
		found[i] = snapshot.Shown(path)
	}
	return found
}

// shown is a report with names of files that every program can read.
func shown(one report.Report) report.Report {
	messages := make([]report.Message, len(one.Messages))
	for i, message := range one.Messages {
		message.Path = snapshot.Shown(message.Path)
		messages[i] = message
	}
	one.Messages = messages
	return one
}

func orNone(lines []string) []string {
	if len(lines) == 0 {
		return []string{"none"}
	}
	return lines
}

// answer of the model, by the schema.
type answer struct {
	searched  bool // whether there is a list of findings, which can be empty
	findings  []Finding
	decisions []decision
	earlier   []state
}

// decision of the counter-check about a finding.
type decision struct {
	Number   *whole  `json:"number"`
	Decision *string `json:"decision"`
	Reason   *string `json:"reason"`
	Severity *string `json:"severity"`
	Path     *string `json:"path"`
	Line     *whole  `json:"line"`
	Title    *string `json:"title"`
	Text     *string `json:"text"`
	Security bool    `json:"security"`
}

// state of an earlier finding.
type state struct {
	Number *whole  `json:"number"`
	State  *string `json:"state"`
	Reason *string `json:"reason"`
	Path   *string `json:"path"`
	Line   *whole  `json:"line"`
}

var errUnfit = errors.New("it does not fit the schema")

// read an answer. The API promises that it fits the schema, but nothing here relies on it.
func (a *answer) read(data []byte) error {
	var found *struct {
		Findings []struct {
			Kind, Rule, Severity, Path *string
			Line                       *whole
			Title, Text                *string
			Analyser                   string
			Security                   bool
		}
		Decisions []decision
		Earlier   []state
	}
	if err := json.Unmarshal(data, &found); err != nil {
		return err
	}
	if found == nil {
		return errUnfit
	}
	*a = answer{searched: found.Findings != nil, decisions: found.Decisions, earlier: found.Earlier}
	for _, one := range found.Findings {
		if slices.Contains([]*string{one.Kind, one.Rule, one.Severity, one.Path, one.Title, one.Text}, nil) || one.Line == nil ||
			*one.Kind != defect && *one.Kind != cleanCode {
			return errUnfit
		}
		made := Finding{Kind: *one.Kind, Rule: *one.Rule, Severity: *one.Severity, Path: *one.Path, Line: int(*one.Line), Title: *one.Title, Text: *one.Text,
			Analyser: one.Analyser, Key: []string{}, Security: one.Security}
		if made.Kind == cleanCode {
			made.Severity = none
		}
		a.findings = append(a.findings, made)
	}
	for _, one := range a.decisions {
		if one.Number == nil || one.Decision == nil || *one.Decision == "drop" && one.Reason == nil ||
			*one.Decision == "correct" && (slices.Contains([]*string{one.Severity, one.Path, one.Title, one.Text}, nil) || one.Line == nil) {
			return errUnfit
		}
	}
	for _, one := range a.earlier {
		if one.Number == nil || slices.Contains([]*string{one.State, one.Reason, one.Path}, nil) || one.Line == nil {
			return errUnfit
		}
	}
	return nil
}

func (r *running) ask(ctx context.Context, task string) (*answer, error) {
	found := &answer{}
	used, err := r.Model.ask(ctx, r.system, r.material, task, r.tools, answerSchema, found.read)
	r.result.Usage.add(used)
	return found, err
}

func (r *running) listing(found []Finding) string {
	return "\n--- " + r.Marker + " findings\n" + numbered(found) + "\n--- " + r.Marker + " end"
}

func (r *running) wanted(one Finding) bool {
	return r.Settings.CleanCode && !slices.ContainsFunc(r.leftRules, func(rule string) bool { return strings.HasPrefix(one.Rule, rule) })
}

func (r *running) begins(step int, found []Finding, decided bool) error {
	titles, dropped := make([]string, len(found)), make([]string, len(r.result.Dropped))
	for i, one := range found {
		titles[i] = one.named()
	}
	for i, one := range r.result.Dropped {
		dropped[i] = one.Finding.named()
	}
	return r.Progress(Progress{r.steps, step, titles, dropped, decided})
}

// think is everything for which the model is needed.
func (r *running) think(ctx context.Context, searches int) error {
	var found []Finding
	var err error
	switch searches {
	case 1:
		found, err = r.oneSearch(ctx)
	case 2:
		found, err = r.searches(ctx)
	}
	if err != nil {
		return err
	}
	language := r.Settings.Language
	var tasks []string
	if len(found) > 0 {
		tasks = append(tasks, prompt("verify", "rules", rules("verify"), "language", language)+r.ofWhole()+r.listing(found))
	}
	if len(r.standing) > 0 && r.LookAgain {
		tasks = append(tasks, prompt("standing", "language", language))
	}
	if err := r.begins(len(r.steps)-2, found, false); err != nil {
		return err
	}
	data := &answer{}
	if len(tasks) > 0 {
		if data, err = r.ask(ctx, strings.Join(tasks, "\n\n")); err != nil {
			return err
		}
	}
	if err := r.decide(found, data.decisions); err != nil {
		return err
	}
	if err := r.begins(len(r.steps)-1, r.result.Findings, true); err != nil {
		return err
	}
	if !r.LookAgain {
		r.result.Findings = append(r.result.Findings, r.standing...)
		return nil
	}
	return r.followUp(data.earlier)
}

func (r *running) ofWhole() string {
	if r.Snapshot.IsWhole() {
		return prompt("whole")
	}
	return ""
}

// again says what the searches have to know about the kind of the review.
func (r *running) again() string {
	text := r.ofWhole()
	if len(r.standing) > 0 {
		text += prompt("again")
	}
	if since := r.Snapshot.Since; since != "" {
		text += prompt("new-part", "since", characters.First(since, 12))
	}
	return text
}

func (r *running) ofRequirements() string {
	if len(r.checked.Tree) > 0 {
		return prompt("requirements")
	}
	return ""
}

// oneSearch is for a small push.
func (r *running) oneSearch(ctx context.Context) ([]Finding, error) {
	if err := r.begins(1, nil, false); err != nil {
		return nil, err
	}
	clean := "no-clean"
	if r.Settings.CleanCode {
		clean = "and-clean"
	}
	found, err := r.search(ctx, 1, prompt("only-search", "language", r.Settings.Language)+prompt(clean)+r.ofRequirements()+r.again()+"\n"+rules("sequence"))
	return slices.DeleteFunc(found, func(one Finding) bool { return one.Kind != defect && !r.wanted(one) }), err
}

// @relation(REV-003, scope=function)
func (r *running) searches(ctx context.Context) ([]Finding, error) {
	if err := r.begins(1, nil, false); err != nil {
		return nil, err
	}
	language, again := r.Settings.Language, r.again()
	found, err := r.search(ctx, 1, prompt("search", "language", language)+r.ofRequirements()+again)
	if err != nil {
		return nil, err
	}
	if err := r.begins(2, found, false); err != nil {
		return nil, err
	}
	more, err := r.search(ctx, 2, prompt("sequence", "rules", rules("sequence"), "language", language)+again+r.listing(found))
	if err != nil {
		return nil, err
	}
	found = append(found, more...)
	if !r.Settings.CleanCode {
		return found, nil
	}
	if err := r.begins(3, found, false); err != nil {
		return nil, err
	}
	remarks, err := r.search(ctx, 3, prompt("clean", "language", language)+again+r.listing(found))
	return append(found, slices.DeleteFunc(remarks, func(one Finding) bool { return one.Kind != cleanCode || !r.wanted(one) })...), err
}

// search gives what can be published. The rest is noted as dropped.
func (r *running) search(ctx context.Context, number int, task string) ([]Finding, error) {
	data, err := r.ask(ctx, task)
	if err == nil && !data.searched {
		err = &ModelError{"no readable answer: " + errUnfit.Error()}
	}
	if err != nil {
		return nil, err
	}
	var usable []Finding
	for _, one := range data.findings {
		one.Search = number
		problem, err := r.problem(one)
		if err != nil {
			return nil, err
		}
		if problem != "" {
			r.result.drop(one, problem)
		} else {
			usable = append(usable, one)
		}
	}
	return usable, nil
}

// problem says why a finding cannot be published, or nothing.
func (r *running) problem(one Finding) (string, error) {
	regular, err := r.Snapshot.IsRegular(one.Path)
	if err != nil {
		return "", err
	}
	if !regular {
		return "the file does not exist at the reviewed commit", nil
	}
	content, err := r.Snapshot.Content(one.Path)
	if err != nil {
		return "", err
	}
	if one.Line < 1 || one.Line > max(1, len(snapshot.SplitLines(content))) {
		return "the line does not exist at the reviewed commit", nil
	}
	if one.Kind == defect && !slices.Contains(severities, one.Severity) {
		return "a defect needs a severity", nil
	}
	return "", nil
}

func (r *running) decide(found []Finding, decisions []decision) error {
	byNumber := map[whole]decision{}
	for _, one := range decisions {
		byNumber[*one.Number] = one
	}
	remarks := 0
	for i, one := range found {
		decided, ok := byNumber[whole(i+1)]
		if !ok {
			r.result.drop(one, "the counter-check gave no decision")
			continue
		}
		if *decided.Decision == "drop" {
			r.result.drop(one, *decided.Reason)
			continue
		}
		one.Security = one.Security || decided.Security // either of the two is enough
		if *decided.Decision == "correct" {
			one.Path, one.Line, one.Title, one.Text = *decided.Path, int(*decided.Line), *decided.Title, *decided.Text
			if one.Kind == defect {
				one.Severity = *decided.Severity
			}
			problem, err := r.problem(one)
			if err != nil {
				return err
			}
			if problem != "" {
				r.result.drop(one, problem)
				continue
			}
		}
		if one.Kind == cleanCode {
			if remarks++; remarks > maxRemarks {
				r.result.drop(one, fmt.Sprintf("more than %d clean code remarks", maxRemarks))
				continue
			}
		}
		r.result.Findings = append(r.result.Findings, one)
	}
	return nil
}

// followUp says what has become of the earlier findings. Without a decision, a finding stays open.
//
// @relation(REV-005, scope=function)
func (r *running) followUp(states []state) error {
	byNumber := map[whole]state{}
	for _, one := range states {
		byNumber[*one.Number] = one
	}
	for i, one := range r.standing {
		now, ok := byNumber[whole(i+1)]
		if ok && *now.State == "fixed" {
			r.result.Fixed = append(r.result.Fixed, Noted{one, *now.Reason})
			continue
		}
		if ok {
			moved := one
			moved.Path, moved.Line = *now.Path, int(*now.Line)
			problem, err := r.problem(moved)
			if err != nil {
				return err
			}
			if problem == "" {
				one = moved
			}
		}
		r.result.Findings = append(r.result.Findings, one)
	}
	return nil
}

// check the requirements and the scopes of the markers.
func check(s *snapshot.Snapshot, settings *config.Review) (*requirements.Result, error) {
	names := &settings.StatusNames
	if !settings.CheckStatus {
		names = nil
	}
	found, err := requirements.Check(s, settings.NeedParent, names, settings.CheckScope)
	if err != nil || !settings.CheckScope || found.Trees == nil {
		return found, err
	}
	problems, lines, err := scopes.Check(s, found.Trees.After, found.Trees.Before, settings.ScopeLimits)
	found.Problems, found.Scopes = append(found.Problems, problems...), lines
	return found, err
}

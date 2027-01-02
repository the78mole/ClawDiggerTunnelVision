package review

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/analysers"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/openssf"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/report"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/requirements"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
	translated "github.com/the78mole/ClawDiggerTunnelVision/internal/texts"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/vulnerabilities"
)

// What fixed checks have found. The model has no say in it.

// maxFacts is the number of errors in the tree of requirements, and also of known vulnerabilities. 0 stands for no limit.
const maxFacts = 20

// addChecks adds what the fixed checks say about a change. known are the open findings of fixed checks of an earlier review.
func (r *running) addChecks(ctx context.Context, problems []requirements.Problem, known []Finding) error {
	r.result.Requirements = append(r.result.Requirements, r.checked.Tree...)
	fromLists, others := divided(known, func(one Finding) bool { return analysers.WithList(one.Analyser) })
	if len(r.Snapshot.Only) == 0 && r.Packages != nil {
		if err := addPackages(ctx, r.Snapshot.WithoutSince(), r.Packages, r.Texts, r.result, fromLists); err != nil {
			return err
		}
	}
	var lost []Finding
	if slices.Contains(r.Settings.Rules, "openssf") && !r.Snapshot.IsWhole() {
		found, err := openssf.Worsened(r.Snapshot)
		if err != nil {
			return err
		}
		lost = ofOpenSSF(found, r.Texts)
	}
	before, others := divided(others, func(one Finding) bool { return one.Analyser == openssf.Name })
	r.result.add(lost, before, "findings about the criteria of the OpenSSF", maxFacts)
	r.result.addRequirements(ofRequirements(problems, &r.Settings, r.Texts), others)
	return nil
}

// divided gives those for which something holds, and the others.
func divided(all []Finding, holds func(Finding) bool) (yes, no []Finding) {
	for _, one := range all {
		if holds(one) {
			yes = append(yes, one)
		} else {
			no = append(no, one)
		}
	}
	return yes, no
}

// addPackages adds packages with a known vulnerability.
//
// @relation(REV-078, scope=function)
func addPackages(ctx context.Context, s *snapshot.Snapshot, packages *vulnerabilities.Finder, t translated.Texts, to *Result, earlier []Finding) error {
	results, err := packages.Find(ctx, s)
	if err != nil {
		return err
	}
	for _, found := range results {
		tool := found.Report.Tool
		var own []Finding
		own, earlier = divided(earlier, func(one Finding) bool { return one.Analyser == tool })
		unread := map[string]bool{}
		for path := range found.Unread {
			unread[snapshot.Shown(path)] = true
		}
		lost, own := divided(own, func(one Finding) bool { return !found.Complete || unread[one.Path] })
		to.Findings = append(to.Findings, lost...) // nobody knows if they are fixed
		facts := make([]Finding, len(found.Hits))
		for i, hit := range found.Hits {
			facts[i] = ofPackage(hit, tool, t)
			found.Report.Messages = append(found.Report.Messages, report.Message{Tool: tool, Path: hit.Path, Line: hit.Line, Rule: hit.ID, Text: facts[i].Title})
		}
		most := maxFacts
		if s.IsWhole() {
			most = 0
		}
		if more := to.add(facts, own, "known vulnerabilities", most); more > 0 {
			found.Report.State += fmt.Sprintf(", %d more are not listed", more)
		}
		to.Reports = append(to.Reports, shown(found.Report))
	}
	to.add(nil, earlier, "", maxFacts) // the change does not touch their files any more
	return nil
}

func ofPackage(hit vulnerabilities.Hit, tool string, t translated.Texts) Finding {
	title, severity := vulnerabilities.Known, "medium"
	if hit.Unsound {
		title, severity = vulnerabilities.Unsound, "low"
	}
	more := []string{t.Say(vulnerabilities.NotFixed)}
	if len(hit.Fixed) > 0 {
		more[0] = t.Say(vulnerabilities.Fixed, strings.Join(hit.Fixed, " / "))
	}
	if len(hit.Systems) > 0 {
		more = append(more, t.Say(vulnerabilities.OnlyOn, strings.Join(hit.Systems, ", ")))
	}
	if len(hit.Aliases) > 0 {
		more = append(more, t.Say(vulnerabilities.OtherNames, strings.Join(hit.Aliases, ", ")))
	}
	return Finding{Kind: defect, Rule: hit.ID, Severity: severity, Path: snapshot.Shown(hit.Path), Line: hit.Line,
		Title: t.Say(title, hit.Package, hit.Version, hit.ID, hit.Title), Text: strings.Join(more, " "), Analyser: tool,
		Key: []string{hit.ID, hit.Package, hit.Version}}
}

// addFacts adds what fixed checks say about a whole repository, for a review in parts.
func addFacts(ctx context.Context, s *snapshot.Snapshot, settings *config.Review, t translated.Texts, to *Result, packages *vulnerabilities.Finder) error {
	if packages != nil {
		if err := addPackages(ctx, s, packages, t, to, nil); err != nil {
			return err
		}
	}
	checked, err := check(s, settings)
	if err != nil {
		return err
	}
	to.addRequirements(ofRequirements(checked.Problems, settings, t), nil)
	if slices.Contains(settings.Rules, "openssf") {
		found, err := openssf.Criteria(s)
		if err != nil {
			return err
		}
		for _, one := range found {
			files := make([]string, len(one.Files))
			for i, path := range one.Files {
				files[i] = snapshot.Shown(path)
			}
			one.Files = files
			to.Criteria = append(to.Criteria, one)
		}
	}
	to.sort()
	return nil
}

// add puts findings of a fixed check into the result. Gives the number of those that are too many.
func (r *Result) add(facts, earlier []Finding, what string, most int) int {
	kept, fresh := r.compare(facts, earlier)
	room := len(fresh)
	if most > 0 {
		room = min(room, max(0, most-len(kept)))
	}
	r.Findings = append(append(r.Findings, kept...), fresh[:room]...)
	for _, one := range fresh[room:] {
		r.drop(one, fmt.Sprintf("more than %d %s", most, what))
	}
	return len(fresh) - room
}

// addRequirements gives scopes a limit of their own, so that they never take the place of an error that blocks.
func (r *Result) addRequirements(facts, earlier []Finding) {
	ofScopes := func(one Finding) bool { return strings.HasPrefix(one.Rule, "scope-") }
	scopesNow, errorsNow := divided(facts, ofScopes)
	scopesBefore, errorsBefore := divided(earlier, ofScopes)
	r.add(errorsNow, errorsBefore, "errors in the requirements", maxFacts)
	r.add(scopesNow, scopesBefore, "scopes of markers", maxFacts)
}

// compare gives the errors that an earlier review already reported, and the new ones. What is gone counts as fixed.
func (r *Result) compare(facts, earlier []Finding) (kept, fresh []Finding) {
	known := map[string][]Finding{}
	var order []string
	for _, one := range earlier {
		key := one.oldKey()
		if len(one.Key) > 0 {
			key = one.newKey()
		}
		if _, ok := known[key]; !ok {
			order = append(order, key)
		}
		known[key] = append(known[key], one)
	}
	for _, one := range facts {
		key := one.newKey()
		if len(known[key]) == 0 {
			key = one.oldKey()
		}
		if same := known[key]; len(same) > 0 {
			one.Origin, known[key] = same[0].Origin, same[1:]
			kept = append(kept, one)
		} else {
			fresh = append(fresh, one)
		}
	}
	for _, key := range order {
		for _, one := range known[key] {
			r.Fixed = append(r.Fixed, Noted{one, ""})
		}
	}
	return kept, fresh
}

// serious errors break the documents or a rule that the project has set. The others can be intended.
var serious = []string{"syntax", "duplicate-uid", "missing-target", "cycle", "unapproved"}

// ofRequirements are errors in the tree of requirements.
//
// @relation(REV-039, REV-133, REV-140, scope=function)
func ofRequirements(problems []requirements.Problem, settings *config.Review, t translated.Texts) []Finding {
	found := make([]Finding, len(problems))
	for i, one := range problems {
		severity := "low"
		if slices.Contains(serious, one.Rule) || one.Rule == "without-parent" && settings.NeedParent != nil {
			severity = "medium"
		}
		text := one.Text(t)
		found[i] = Finding{Kind: defect, Rule: one.Rule, Severity: severity, Path: snapshot.Shown(one.Path), Line: one.Line, Title: text, Text: text,
			Analyser: "StrictDoc", Key: one.Key}
	}
	return found
}

// ofOpenSSF is what the change takes away from the criteria of the OpenSSF.
//
// @relation(REV-134, scope=function)
func ofOpenSSF(problems []openssf.Problem, t translated.Texts) []Finding {
	found := make([]Finding, len(problems))
	for i, one := range problems {
		found[i] = Finding{Kind: defect, Rule: one.Rule, Severity: one.Severity, Path: snapshot.Shown(one.Path), Title: t.Say(one.Text), Text: t.Say(one.Text),
			Analyser: openssf.Name, Key: []string{one.Rule}}
	}
	return found
}

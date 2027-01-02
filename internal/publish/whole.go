package publish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/github"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/openssf"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/texts"
)

// Analysers that compare with a public list. What they find is no secret.
var withList = []string{"RustSec"}

var (
	// Rules about security: those of this service, those of ruff, and what zizmor reports.
	securityRule = regexp.MustCompile(`(?i)^((SEC|CI)-|ERR-05|S[0-9]|zizmor|CWE|CVE)`)
	// Words that hint at a security hole behind another rule, only as a net below the answer of the model.
	securityWord = regexp.MustCompile(`(?i)vulnerab|exploit|attack|bypass|unauthori[sz]|signed[ -]in|malicious|untrusted|inject|travers|` +
		`credential|password|passphrase|secret|(api|private|access)[ _-]?(key|token)|CWE-|CVE-|\b(XSS|CSRF|SSRF|RCE)\b`)
)

// Confidential says whether a finding could be a security hole. One hint is enough, and the model cannot take one back.
//
// @relation(REV-053, scope=function)
func (f Finding) Confidential() bool {
	// The list is public, and so is Cargo.lock wherever this matters. The model could write this name, too.
	if f.isFixedCheck() && slices.Contains(withList, f.Analyser) {
		return false
	}
	return f.Kind == "defect" && (f.Security || f.Severity == "critical" || f.Analyser == "zizmor" || securityRule.MatchString(f.Rule) ||
		securityWord.MatchString(f.Title+" "+f.Text))
}

func wholeMark(name string) string { return "<!-- clawdigger:whole:" + name + " -->" }

func wholeTitle(review *Review, t texts.Texts) string {
	return "ClawDigger: " + t.Say("review of the whole repository, commit {}", commit(review.Head))
}

// wholeIssue is the text of the issue with the findings of a whole repository, which has the address "repository". Of the
// confidential ones it only says that they exist, not even how many. advisories: where they stand, empty if only on the web
// page.
//
// @relation(REV-053, scope=function)
func wholeIssue(review *Review, mark string, advisories []string, repository string, t texts.Texts) string {
	public := slices.DeleteFunc(slices.Clone(review.Findings), Finding.Confidential)
	lines := []string{mark}
	if len(public) < len(review.Findings) {
		lines = append(lines, "> [!IMPORTANT]\n> "+whereSecretsAre(advisories, t), "")
	}
	defects, remarks := byLevel(public)
	lines = append(lines, fmt.Sprintf("%s: %d. %s: %d. %s", t.Say("Findings"), len(defects), t.Say("Clean code remarks"), len(remarks),
		t.Say("This is only a hint, not an approval.")))
	if review.Parts.Done < review.Parts.Total {
		lines = append(lines, "", t.Say("Only {} of {} parts were reviewed.", review.Parts.Done, review.Parts.Total))
	}
	for _, one := range review.Reports {
		if slices.Contains(withList, one.Tool) && one.State != "ran" {
			lines = append(lines, "", t.Say("Comparison with the list of known vulnerabilities, {}: {}", one.Tool, line(one.State)))
		}
	}
	if len(review.LeftOut) > 0 {
		paths := make([]string, 0, maxFiles)
		for _, path := range review.LeftOut[:min(len(review.LeftOut), maxFiles)] {
			paths = append(paths, asCode(path))
		}
		if more := len(review.LeftOut) - maxFiles; more > 0 {
			paths = append(paths, t.Say("{} more", more))
		}
		lines = append(lines, "", t.Say("Not reviewed, too large")+": "+strings.Join(paths, ", "))
	}
	var blocks []string
	if len(review.Criteria) > 0 { // in front, because a long list of findings can cut off the end
		blocks = append(blocks, criteria(review.Criteria, t))
	}
	for _, one := range []struct {
		title  string
		chosen []Finding
	}{{"Findings", defects}, {"Clean code", remarks}} {
		if len(one.chosen) > 0 {
			blocks = append(blocks, "\n### "+t.Say(one.title)+"\n")
		}
		for _, found := range one.chosen {
			blocks = append(blocks, placed(found, review.Head, repository, t))
		}
	}
	return filled(lines, blocks, footer(review, nil, t), t)
}

func whereSecretsAre(advisories []string, t texts.Texts) string {
	switch len(advisories) {
	case 0:
		return t.Say("There are also findings that could be security holes. They only stand on the web page of ClawDigger.")
	case 1:
		return t.Say("There are also findings that could be security holes. They stand in a [private draft of a security advisory]({}).", advisories[0])
	}
	links := make([]string, 0, len(advisories))
	for i, one := range advisories {
		links = append(links, fmt.Sprintf("[%d](%s)", i+1, one))
	}
	return t.Say("There are also findings that could be security holes. They stand in private drafts of security advisories: {}.", strings.Join(links, ", "))
}

// stateSigns stand in front of the state of a criterion.
var stateSigns = map[string]string{"met": "✅", "missing": "❌", "unknown": "❔"}

// criteria is the table with those of the OpenSSF.
//
// @relation(REV-135, scope=function)
func criteria(all []Criterion, t texts.Texts) string {
	lines := []string{"\n### " + t.Say("Criteria of the OpenSSF") + "\n",
		t.Say("Only the files of the repository were compared. This is not the score of the OpenSSF Scorecard."), "",
		fmt.Sprintf("| %s | %s | %s |", t.Say("Criterion"), t.Say("State"), t.Say("Note")), "| --- | --- | --- |"}
	for _, one := range all {
		if name, state, note := one.told(t, func(path string) string { return strings.ReplaceAll(asCode(path), "|", `\|`) }); name != "" {
			lines = append(lines, fmt.Sprintf("| %s | %s | %s |", name, state, note))
		}
	}
	return strings.Join(lines, "\n")
}

// wholeAdvisory is the text and the severity of the private draft with the confidential findings.
//
// @relation(REV-053, scope=function)
func wholeAdvisory(review *Review, mark, repository string, t texts.Texts) (text, severity string) {
	found, _ := byLevel(slices.DeleteFunc(slices.Clone(review.Findings), func(one Finding) bool { return !one.Confidential() }))
	if len(found) == 0 {
		return "", ""
	}
	blocks := make([]string, 0, len(found))
	for _, one := range found {
		blocks = append(blocks, placed(one, review.Head, repository, t))
	}
	return filled([]string{mark, t.Say("A language model has found this. Check each finding before you publish anything."), ""}, blocks,
		footer(review, nil, t), t), found[0].Severity
}

// byLevel gives the defects, the worst first, and the remarks about clean code.
func byLevel(findings []Finding) (defects, remarks []Finding) {
	for _, one := range findings {
		if one.Kind == "defect" {
			defects = append(defects, one)
		} else {
			remarks = append(remarks, one)
		}
	}
	slices.SortStableFunc(defects, func(a, b Finding) int {
		return slices.Index(Severities, a.Severity) - slices.Index(Severities, b.Severity)
	})
	return defects, remarks
}

func placed(found Finding, head, repository string, t texts.Texts) string {
	return fmt.Sprintf("[%s, %s](%s/blob/%s/%s#L%d)\n\n%s\n", asCode(found.Path), t.Say("line {}", found.Line), repository, head, escape(found.Path), found.Line,
		folded(found, t, ""))
}

// spot tells whether a finding stands in an earlier draft already.
type spot struct {
	path  string
	line  int
	title string
}

// writeWhole writes the issue, and before that the draft with the confidential findings. A review that goes on with an earlier
// one writes the same issue again. People may have changed the draft of the earlier one, so what is new gets a draft of its
// own.
//
// @relation(REV-053, REV-103, REV-121, scope=function)
func (w *writing) writeWhole(ctx context.Context) error {
	results, err := w.Store.WholeResults(ctx, w.post.Job)
	if err != nil {
		return err
	}
	if len(results) == 0 {
		return errors.New("nothing is known of the parts of the repository")
	}
	known, drafts, issue := map[spot]bool{}, []string{}, 0
	last := results[len(results)-1]
	for _, one := range results {
		if one.Issue != 0 {
			issue = one.Issue
		}
		if one.Job == last.Job || one.Advisory == "" {
			continue
		}
		drafts = append(drafts, one.Advisory)
		var earlier Review
		if err := json.Unmarshal(one.Data, &earlier); err != nil {
			return fmt.Errorf("an earlier review is not readable: %w", err)
		}
		for _, found := range earlier.Findings {
			if found.Confidential() {
				known[spot{found.Path, found.Line, found.Title}] = true
			}
		}
	}
	title, repository := wholeTitle(&w.review, w.t), w.Settings.URL+"/"+w.post.Repository
	secret := w.review
	secret.Findings = slices.DeleteFunc(slices.Clone(secret.Findings), func(one Finding) bool {
		return !one.Confidential() || known[spot{one.Path, one.Line, one.Title}]
	})
	refused := ""
	if last.Advisory == "" && len(secret.Findings) > 0 {
		mark := wholeMark(last.Mark)
		text, severity := wholeAdvisory(&secret, mark, repository, w.t)
		last.Advisory, err = w.Platform.WriteAdvisory(ctx, w.post.Repository, title, text, mark, severity)
		if github.IsLasting(err) {
			refused, last.Advisory = err.Error(), ""
			w.log.Warn("confidential findings only stand on the web page", "error", err)
		} else if err != nil {
			return err
		}
		if err := w.Store.KeepAdvisory(ctx, last.Job, last.Advisory, refused); err != nil {
			return err
		}
	}
	if last.Advisory != "" {
		drafts = append(drafts, last.Advisory)
	}
	if refused != "" { // only the web page has all of them
		drafts = nil
	}
	mark := wholeMark(results[0].Mark)
	if issue, err = w.Platform.WriteIssue(ctx, w.post.Repository, title, wholeIssue(&w.review, mark, drafts, repository, w.t), mark, issue); err != nil {
		return err
	}
	return w.Store.KeepIssue(ctx, last.Job, issue)
}

// Told says in words what a criterion is, how it stands and why. Unknown ones are empty, because only these words come from the
// engine.
func (c Criterion) Told(t texts.Texts) (name, state, note string) {
	return c.told(t, func(path string) string { return path })
}

// told with the names of files as "shown" writes them.
func (c Criterion) told(t texts.Texts, shown func(path string) string) (name, state, note string) {
	name, state = openssf.Names[c.Name], openssf.States[c.State]
	if name == "" || state == "" {
		return "", "", ""
	}
	first, more := openssf.FirstFiles(c.Files)
	files := make([]string, 0, len(first)+1)
	for _, path := range first {
		files = append(files, shown(path))
	}
	if more > 0 {
		files = append(files, t.Say("{} more", more))
	}
	note = strings.Join(files, ", ")
	if text := openssf.Notes[c.Note]; text != "" {
		note = strings.TrimSpace(t.Say(text) + " " + note)
	}
	return t.Say(name), stateSigns[c.State] + " " + t.Say(state), note
}

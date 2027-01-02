package publish

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/report"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/texts"
)

const (
	home = "https://github.com/the78mole/ClawDiggerTunnelVision"
	// Pictures of the levels, from this repository. Without access to it, GitHub shows their names.
	badges = "https://raw.githubusercontent.com/the78mole/ClawDiggerTunnelVision/main/docs/badges"

	// For the lists of findings in the text of a review. What they leave is for the findings without a comment.
	openRoom = 25_000
	doneRoom = 10_000

	maxTree    = 150
	maxFiles   = 10 // for one part of the change
	maxUnknown = 10 // entries in the settings

	guideMark   = "<!-- clawdigger:guide -->"
	reviewMark  = "<!-- clawdigger:review:"
	findingMark = "<!-- clawdigger:finding:"
	fixedMark   = "<!-- clawdigger:fixed -->"
	// The conversation of the fixed finding was closed. If it is open all the same, a person has opened it again.
	closedMark = "<!-- clawdigger:closed -->"
)

// The results, as they stand in the pull request and in the database.
const (
	Recommended = "Changes recommended" // a finding that blocks is open
	OnlySmall   = "Only small remarks"
	NoneOpen    = "No open findings"
)

var resultSigns = map[string]string{Recommended: "🔴", OnlySmall: "🟡", NoneOpen: "🟢"}

// Severities of findings, the heaviest first.
var Severities = []string{"critical", "high", "medium", "low"}

// Blocks says whether an open finding of this severity means that changes are recommended.
func Blocks(severity string) bool { return slices.Contains(Severities[:3], severity) }

func countBlocking(findings []Finding) (count int) {
	for _, one := range findings {
		if one.blocks() {
			count++
		}
	}
	return count
}

// guide is the comment that every later review of the pull request replaces. Findings that a person has closed do not count.
//
// @relation(REV-006, REV-106, REV-136, scope=function)
func guide(review *Review, described *Described, t texts.Texts, found []Entry, overruled string, unknown []config.Unknown) string {
	var findings []Finding
	for _, one := range found {
		if one.pending() {
			findings = append(findings, one.Finding)
		}
	}
	lines := []string{guideMark, "## " + t.Say("Reviewer's guide"), ""}
	if described == nil {
		lines = append(lines, t.Say("There is no description, because the model gave no answer."), "")
	} else {
		lines = append(lines, safe(described.Summary), "")
		if described.Cut {
			lines = append(lines, t.Say("The description covers only the first part of this large change."), "")
		}
	}
	lines = append(lines, verdict(findings, t))
	if overruled != "" {
		lines = append(lines, "", "⚠️ "+t.Say("This repository has two settings files. Only {} counts, and {} has no effect.", asCode(config.Files[0]), asCode(overruled)))
	}
	if len(unknown) > 0 {
		lines = append(lines, leftOut(unknown, t)...)
	}
	if review.Since != "" {
		lines = append(lines, "", t.Say("Only the part since commit {} was reviewed.", commit(review.Since)))
	}
	return filled(lines, guideBlocks(review, described, t), footer(review, described, t), t)
}

func commit(name string) string { return fmt.Sprintf("%.12s", name) }

func verdict(findings []Finding, t texts.Texts) string {
	result := "✓ " + t.Say("No blocking finding")
	if blocking := countBlocking(findings); blocking > 0 {
		result = "✗ " + t.Say("Blocking findings: {}", blocking)
	}
	levels, remarks := map[string]int{}, 0
	for _, one := range findings {
		if one.Kind == "defect" {
			levels[one.Severity]++
		} else if one.Kind == "clean_code" {
			remarks++
		}
	}
	var counts []string
	for _, level := range Severities {
		if levels[level] > 0 {
			counts = append(counts, fmt.Sprint(levels[level], " ", t.Say(level)))
		}
	}
	if counts == nil {
		counts = []string{t.Say("none")}
	}
	return fmt.Sprintf("**%s.** %s: %s. %s: %d. %s", result, t.Say("Findings"), strings.Join(counts, ", "), t.Say("Clean code remarks"), remarks,
		t.Say("This is only a hint, not an approval."))
}

// leftOut are entries in the settings of the repository that this version does not know.
func leftOut(unknown []config.Unknown, t texts.Texts) []string {
	lines := []string{"", "⚠️ " + t.Say("The service does not know these entries in the settings of the repository and leaves them out. Either they are "+
		"misspelt, or they need a newer version of the service."), ""}
	for _, one := range unknown[:min(len(unknown), maxUnknown)] {
		lines = append(lines, "- "+t.Say("line {}", one.Line)+": "+asCode(one.Name))
	}
	if more := len(unknown) - maxUnknown; more > 0 {
		lines = append(lines, fmt.Sprintf("- … (+%d)", more))
	}
	if slices.ContainsFunc(unknown, config.Unknown.IsAboutApprovals) {
		lines = append(lines, "", t.Say("As long as there is an unknown entry under approve, only a person approves pull requests here."))
	}
	return lines
}

func guideBlocks(review *Review, described *Described, t texts.Texts) (blocks []string) {
	if described != nil && len(described.Parts) > 0 {
		blocks = append(blocks, "\n### "+t.Say("In this order")+"\n")
		for i, part := range described.Parts {
			paths := make([]string, 0, maxFiles)
			for _, path := range part.Files[:min(len(part.Files), maxFiles)] {
				paths = append(paths, asCode(path))
			}
			text := fmt.Sprintf("%d. **%s:** %s", i+1, line(part.Title), safe(strings.Join(fields(part.Text), " ")))
			if len(paths) > 0 {
				text += "<br>" + strings.Join(paths, ", ")
			}
			blocks = append(blocks, text)
		}
	}
	if len(review.Reports) > 0 {
		blocks = append(blocks, details(t.Say("Static analysers"), reports(review, t), false))
	}
	if tree := review.Requirements; len(tree) > 0 {
		shown := []string{"```text"}
		for _, one := range tree[:min(len(tree), maxTree)] {
			one = strings.NewReplacer("`", "'", "\r", " ").Replace(strings.ToValidUTF8(one, "\uFFFD"))
			if runes := []rune(one); len(runes) > maxLine {
				one = string(runes[:maxLine])
			}
			shown = append(shown, one)
		}
		if more := len(tree) - maxTree; more > 0 {
			shown = append(shown, t.Say("{} more lines", more))
		}
		blocks = append(blocks, details(t.Say("Requirements"), strings.Join(append(shown, "```"), "\n"), false))
	}
	return blocks
}

// @relation(REV-114, scope=function)
func reports(review *Review, t texts.Texts) string {
	head := make([]string, 0, 5)
	for _, name := range []string{"Analyser", "Files", "State", "Messages", "Confirmed"} {
		head = append(head, t.Say(name))
	}
	rows := []string{"| " + strings.Join(head, " | ") + " |", "| --- | --: | --- | --: | --: |"}
	for _, one := range review.Reports {
		confirmed := 0
		for _, found := range review.Findings {
			if found.Analyser == one.Tool && found.Origin == nil {
				confirmed++
			}
		}
		tool, state := one.Tool, one.State
		if state == "ran" || state == "not installed" || state == report.LeftOut {
			state = t.Say(state)
		}
		if tool == report.Deleted {
			tool = t.Say(tool)
		}
		rows = append(rows, fmt.Sprintf("| %s | %d | %s | %d | %d |", cell(tool), one.Files, cell(state), len(one.Messages), confirmed))
	}
	return strings.Join(rows, "\n")
}

// footer with what it has cost. @relation(REV-014, scope=function)
func footer(review *Review, described *Described, t texts.Texts) []string {
	usage, dollars, models := review.Usage, review.Cost, []string{asCode(review.Model)}
	if described != nil {
		usage, dollars = usage.Plus(described.Usage), dollars+described.Dollars
		if name := asCode(described.Model); name != models[0] {
			models = append(models, name)
		}
	}
	number := func(value int64) string { return t.Number(float64(value), 0) }
	return []string{"", "---", "<sub>" + t.Say("Commit {}, {} reviewed lines, {} $, {} input tokens ({} from the cache), {} output tokens, model {}.",
		commit(review.Head), number(int64(review.Lines)), t.Number(dollars, 2), number(usage.Input+usage.CacheWrite+usage.CacheRead),
		number(usage.CacheRead), number(usage.Output), strings.Join(models, ", ")),
		t.Say("Written by [ClawDigger]({}) with a language model, which can be wrong.", home) + "</sub>"}
}

// States of a finding in the pull request.
const (
	isNew    = "new"
	isOpen   = "open"
	isFixed  = "fixed"
	isClosed = "closed" // by a person on the platform
)

// Entry is a finding as it stands in the pull request.
type Entry struct {
	Finding
	state  string
	remark *platform.Placed // its comment on a line
	commit string           // that fixed it
	reason string
	by     string
	mark   string // hidden name in its comment
}

func (e Entry) pending() bool { return e.state == isNew || e.state == isOpen }

// EarlierFix is a finding that an earlier review has found fixed.
type EarlierFix struct {
	Commit string
	Fixed
}

var marked = regexp.MustCompile(`^(?:` + fixedMark + `\n)?(` + findingMark + `[0-9]+-[0-9]+ -->)`)

// commentOf gives the place of the comment on a line that belongs to a finding, or -1: it stands in the text of a review, or
// somebody has deleted it.
func commentOf(found Finding, mark string, remarks []platform.Placed) int {
	path, at := found.Path, found.Line
	if found.Origin != nil {
		path, at = found.Origin.Path, found.Origin.Line
	}
	return slices.IndexFunc(remarks, func(one platform.Placed) bool {
		if match := marked.FindStringSubmatch(one.Text); match != nil {
			return match[1] == mark
		}
		// Comments of the first version have no mark. Their place is that of the first review.
		return one.Path == path && one.Line == at && (strings.Contains(one.Text+"\n", ": "+line(found.Title)+"**\n") ||
			strings.Contains(one.Text, "<b>"+asHTML(found.Title)+"</b>"))
	})
}

// entries are all findings of the pull request, the open ones first. earlier were fixed before, and placed are the comments of
// this service.
//
// @relation(REV-005, REV-007, scope=function)
func entries(review *Review, job int64, earlier []EarlierFix, placed []platform.Placed, conversations map[int64]platform.Conversation, standing []int64) []Entry {
	left := slices.Clone(placed)
	take := func(found Finding, mark string) *platform.Placed {
		at := commentOf(found, mark, left)
		if at < 0 {
			return nil
		}
		remark := left[at]
		left = slices.Delete(left, at, at+1)
		return &remark
	}
	fixed := func(item Fixed, commit string) Entry {
		mark := item.Finding.mark(0, 0)
		return Entry{Finding: item.Finding, state: isFixed, remark: take(item.Finding, mark), commit: commit, reason: item.Reason, mark: mark}
	}
	var before, now, pending, closed []Entry
	for _, one := range earlier {
		before = append(before, fixed(one.Fixed, one.Commit))
	}
	for _, one := range review.Fixed {
		now = append(now, fixed(one, review.Head))
	}
	for number, found := range review.Findings {
		one := Entry{Finding: found, state: isNew, mark: found.mark(job, number)}
		one.remark = take(found, one.mark)
		if one.remark != nil && conversations[one.remark.ID].Closed {
			one.state, one.by = isClosed, conversations[one.remark.ID].By
			closed = append(closed, one)
			continue
		}
		if found.stands(standing) {
			one.state = isOpen
		}
		pending = append(pending, one)
	}
	return slices.Concat(pending, closed, now, before)
}

// Where the finding of a comment on a file is.
var place = regexp.MustCompile(`(?m)^\[[^\]\n]*\]\([^)\n]*/blob/[^)\n]*\).*$`)

// remarkText of a comment on a line: unfolded as long as the finding is open. closed: whether the conversation of the fixed
// finding is closed.
//
// @relation(REV-005, REV-118, scope=function)
func remarkText(one Entry, t texts.Texts, closed bool) string {
	mark := ""
	if one.mark != "" {
		mark = one.mark + "\n"
	}
	text := shown(one, t)
	if one.state != isFixed {
		return mark + text
	}
	if closed {
		mark += closedMark + "\n"
	}
	if one.remark != nil && one.remark.Line == 0 { // a comment on a file only names its line in the text
		before, _, _ := strings.Cut(one.remark.Text, "<details")
		if at := place.FindString(before); at != "" {
			mark += at + "\n\n"
		}
	}
	return fixedMark + "\n" + mark + text
}

func fixedNote(one Entry, t texts.Texts) string {
	note := t.Say("Fixed with commit {}", commit(one.commit))
	if one.reason != "" {
		note += ": " + line(one.reason)
	}
	return note
}

func shown(one Entry, t texts.Texts) string {
	if one.state != isFixed {
		return folded(one.Finding, t, "")
	}
	return folded(one.Finding, t, fixedNote(one, t))
}

// news are the findings that are not in the pull request yet, and have no comment there after an interruption either.
func news(review *Review, job int64, there []Entry, standing []int64, each func(found Finding, mark string)) {
	for number, found := range review.Findings {
		mark := found.mark(job, number)
		if !found.stands(standing) && !slices.ContainsFunc(there, func(one Entry) bool { return one.remark != nil && one.mark == mark }) {
			each(found, mark)
		}
	}
}

// newRemarks are comments for the new findings on visible lines, which are those that the platform shows in the change.
//
// @relation(REV-007, scope=function)
func newRemarks(review *Review, job int64, visible map[string][]int, there []Entry, standing []int64, t texts.Texts) (remarks []platform.Remark) {
	news(review, job, there, standing, func(found Finding, mark string) {
		if slices.Contains(visible[found.Path], found.Line) {
			remarks = append(remarks, platform.Remark{Path: found.Path, Line: found.Line, Text: remarkText(Entry{Finding: found, state: isNew, mark: mark}, t, false)})
		}
	})
	return remarks
}

// fileRemarks are comments on the file for the new findings on lines that the platform does not show and takes no comment for.
// repository is its address.
//
// @relation(REV-046, scope=function)
func fileRemarks(review *Review, job int64, visible map[string][]int, there []Entry, standing []int64, repository string, t texts.Texts) (remarks []platform.Remark) {
	news(review, job, there, standing, func(found Finding, mark string) {
		lines, changed := visible[found.Path]
		if !changed || slices.Contains(lines, found.Line) {
			return
		}
		text := shown(Entry{Finding: found, state: isNew}, t)
		if found.Line != 0 { // otherwise it is about the whole file, and the platform shows its name
			text = fmt.Sprintf("[%s](%s/blob/%s/%s#L%d), %s\n\n%s", t.Say("line {}", found.Line), repository, review.Head, escape(found.Path), found.Line,
				t.Say("not in the part of the change that GitHub shows"), text)
		}
		remarks = append(remarks, platform.Remark{Path: found.Path, Text: mark + "\n" + text})
	})
	return remarks
}

func result(found []Entry) (text string, pending int) {
	blocking := 0
	for _, one := range found {
		if one.pending() {
			pending++
			if one.blocks() {
				blocking++
			}
		}
	}
	switch {
	case blocking > 0:
		return Recommended, pending
	case pending > 0:
		return OnlySmall, pending
	}
	return NoneOpen, 0
}

// overview is the text of the newest review: the result, a list of all findings, and in full those without a comment on a line.
// pull is the address of the pull request. The comments of writing have no address yet.
//
// @relation(REV-042, scope=function)
func overview(review *Review, found []Entry, pull string, t texts.Texts, writing []platform.Remark) string {
	var pending, done []Entry
	fresh := 0
	for _, one := range found {
		if !one.pending() {
			done = append(done, one)
			continue
		}
		pending = append(pending, one)
		if one.state == isNew {
			fresh++
		}
	}
	outcome, _ := result(found)
	open := t.Say("{} open", len(pending))
	if fresh > 0 {
		open += " (" + t.Say("{} new", fresh) + ")"
	}
	lines := []string{"### " + resultSigns[outcome] + " " + t.Say(outcome), "", fmt.Sprintf("%s: %s, %s. %s %s. %s", t.Say("Findings"), open, t.Say("{} done", len(done)),
		t.Say("Commit"), commit(review.Head), t.Say("This is only a hint, not an approval."))}
	if review.Since != "" {
		lines = append(lines, "", t.Say("Only the part since commit {} was reviewed.", commit(review.Since)))
	}
	list := func(title string, chosen []Entry, room int, unfolded bool) {
		if len(chosen) == 0 {
			return
		}
		items := make([]string, 0, len(chosen))
		for _, one := range chosen {
			items = append(items, item(one, pull, t))
		}
		lines = append(lines, details("<b>"+title+"</b>", strings.Join(fitting(items, room, t), "\n"), unfolded))
	}
	list(t.Say("Open findings: {}", len(pending)), pending, openRoom, true)
	list(t.Say("Done: {}", len(done)), done, doneRoom, false)
	// The fixed ones, too: their text stood in an earlier review, which now only points to this one.
	var alone []string
	for _, one := range slices.Concat(pending, done) {
		if one.remark != nil || slices.Contains(writing, platform.Remark{Path: one.Path, Line: one.Line, Text: remarkText(one, t, false)}) {
			continue
		}
		where := asCode(one.Path)
		if one.Line != 0 {
			where += ", " + t.Say("line {}", one.Line)
		}
		alone = append(alone, where+"\n\n"+shown(one, t)+"\n")
	}
	if len(alone) > 0 {
		lines = append(lines, "", "#### "+t.Say("Without a comment of its own"), "")
		lines = append(lines, fitting(alone, maxBody-openRoom-doneRoom-5_000, t)...)
	}
	return strings.Join(lines, "\n")
}

// replaced is the text of an earlier review. The newest one has the list.
func replaced(address string, t texts.Texts) string {
	return "[" + t.Say("The list of findings is in the newest review.") + "](" + address + ")"
}

func item(one Entry, pull string, t texts.Texts) string {
	title := line(one.Title)
	if one.remark != nil {
		title = fmt.Sprintf("[%s](%s#discussion_r%d)", title, pull, one.remark.ID)
	}
	note := t.Say("still open")
	switch {
	case one.state == isFixed:
		note = fixedNote(one, t)
	case one.state == isClosed && one.by != "":
		note = t.Say("closed by {}", asCode(one.by))
	case one.state == isClosed:
		note = t.Say("closed by hand")
	case one.state == isNew:
		note = t.Say("new")
	}
	start := ""
	if name := one.principle(); name != "" {
		start = "[" + name + "](" + principlePage(name, t.German()) + "): "
	}
	return "- " + badge(one.Finding, t) + " " + start + title + " · " + note
}

func badge(found Finding, t texts.Texts) string {
	level, name, language := "clean-code", t.Say("Clean code"), "en"
	if found.Kind == "defect" {
		level = found.Severity
	}
	if slices.Contains(Severities, level) {
		name = t.Say(level)
	}
	if t.German() {
		language = "de"
	}
	return fmt.Sprintf(`<img src="%s/%s-%s.png" alt="%s" height="20" align="top">`, badges, language, quotes.Replace(level), name)
}

// folded is the finding in a block that can be folded. With the note that it is fixed, it is folded and says so.
func folded(found Finding, t texts.Texts, fixed string) string {
	var lines, source []string
	if fixed != "" {
		if !strings.Contains(fixed, "`") {
			fixed = "**" + fixed + "**"
		}
		lines = append(lines, fixed)
	}
	if found.Text != found.Title {
		lines = append(lines, safe(found.Text))
	}
	if found.Rule != "" {
		source = append(source, asCode(found.Rule))
	}
	if found.isFixedCheck() {
		source = append(source, t.Say("Found by a fixed check, without the model."))
	} else if found.Analyser != "" {
		source = append(source, t.Say("First reported by {}.", line(found.Analyser)))
	}
	if source != nil {
		lines = append(lines, "<sub>"+strings.Join(source, " ")+"</sub>")
	}
	title := badge(found, t) + " "
	if fixed != "" {
		title = "✓ " + title
	}
	if name := found.principle(); name != "" {
		title += fmt.Sprintf(`<b><a href="%s">%s</a>:</b> `, principlePage(name, t.German()), name)
	}
	// The title stands alone in its <b>, because commentOf looks for it.
	return strings.TrimLeft(details(title+"<b>"+asHTML(found.Title)+"</b>", strings.Join(lines, "\n\n"), fixed == ""), "\n")
}

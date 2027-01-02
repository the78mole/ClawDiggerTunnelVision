package web

import (
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/publish"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/texts"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/view"
)

const (
	firstOnes = 8 // entries of the list of what needs a person that are always open
	someNames = 5 // unknown settings that are named there
)

// themes of the page. The first one follows the system.
//
// @relation(REV-952, scope=function)
var themes = []theme{{"auto", "Auto"}, {"light", "Light"}, {"dark", "Dark"}}

type theme struct{ Value, Name string }

var (
	// pageFiles have all links. Exactly those to other sites open in a new tab.
	//
	// @relation(REV-104, scope=line)
	//go:embed pages/*.html
	pageFiles embed.FS
	//go:embed german.json
	germanFile []byte
	german     = func() (found map[string]string) {
		if err := json.Unmarshal(germanFile, &found); err != nil {
			panic(err) // part of the program, and a test reads it
		}
		return found
	}()
	inCode = regexp.MustCompile("`([^`\n]+)`")
	all    = template.Must(template.New("").Funcs(template.FuncMap{
		"mark": mark, "layers": layers, "partsBar": partsBar, "name": nameOf, "address": addressOf, "code": code, "words": words,
		"lines":  func(lines []string) string { return strings.Join(lines, "\n") },
		"list":   func(names []string) string { return strings.Join(names, ", ") },
		"short":  func(commit string) string { return commit[:min(len(commit), 12)] },
		"sub":    func(a, b int) int { return a - b },
		"blocks": publish.Blocks,
	}).ParseFS(pageFiles, "pages/*.html"))
)

// nameOf a pull request or a whole repository. Without a number, only the repository.
func nameOf(repository string, number int) string {
	if number == 0 {
		return repository
	}
	return fmt.Sprintf("%s#%d", repository, number)
}

// addressOf the page of a repository.
func addressOf(repository string) string {
	owner, name, _ := strings.Cut(repository, "/")
	return "/repositories" + inPath(owner, name)
}

// code is text of the model. Only `code` gets a form of its own.
func code(text string) template.HTML {
	return template.HTML(inCode.ReplaceAllString(template.HTMLEscapeString(text), "<code>$1</code>")) //nolint:gosec // escaped first
}

// words breaks a narrow cell of a table only between them.
func words(text any) template.HTML {
	shown, isHTML := text.(template.HTML)
	if !isHTML {
		shown = template.HTML(template.HTMLEscapeString(fmt.Sprint(text))) //nolint:gosec // escaped
	}
	var out strings.Builder
	for i, word := range strings.Split(string(shown), " ") {
		if i > 0 {
			out.WriteByte(' ')
		}
		out.WriteString(`<span class="line">` + word + `</span>`)
	}
	return template.HTML(out.String()) //nolint:gosec // the pieces were escaped
}

// frame is what all pages have in common.
type frame struct {
	Language   string // en or de
	Theme      string
	Title      string
	Tab        string // address of the entry in the menu to which the page belongs
	Inside     bool   // it is for people who may see everything. Only they get the menu, the version and news
	Live       bool   // it updates itself
	Refresh    int    // seconds until a browser without scripts loads it again, 0: never
	Person     string
	Stars      int // -1: not known
	Version    string
	Newest     string
	IsNewer    string
	URL        string // of the platform
	File       string // with the settings of a repository
	WholeStart string
	Menu       view.Menu
	Body       template.HTML
	now        time.Time
	blob       string // address of the files at the commit of a review
}

// page is a frame with the data of one part of it.
type page struct {
	*frame
	X any
}

// With gives a part of the page its own data.
func (p page) With(data any) page { return page{p.frame, data} }

// With is the same for the whole page.
func (f *frame) With(data any) page { return page{f, data} }

// Project has the links to ClawDigger itself.
func (f *frame) Project() project { return theProject }

// Themes that a person can choose.
func (f *frame) Themes() []theme { return themes }

// CostDays are those with their cost.
func (f *frame) CostDays() int { return view.CostDays }

type tab struct {
	Address, Name, About string
	Count                int
}

// Tabs of the menu.
func (f *frame) Tabs() []tab {
	return []tab{{"/", "Overview", "Needs a person", f.Menu.Needs}, {"/repositories", "Repositories", "Active", f.Menu.Active}, {"/consumption", "Cost", "", 0},
		{"/tokens", "Access tokens", "", 0}}
}

func (f *frame) translated(text string) string {
	if f.Language == "de" {
		if found, known := german[text]; known {
			return found
		}
	}
	return text
}

// T is a text of this page in the language of the reader. The values are escaped, except those that are HTML already, such as
// links.
func (f *frame) T(text string, values ...any) template.HTML {
	if len(values) == 1 {
		if list, ok := values[0].([]any); ok {
			values = list
		}
	}
	parts := strings.Split(f.translated(text), "{}")
	var out strings.Builder
	for i, part := range parts {
		out.WriteString(template.HTMLEscapeString(part))
		if i >= len(values) || i == len(parts)-1 {
			continue
		}
		if html, ok := values[i].(template.HTML); ok {
			out.WriteString(string(html))
		} else {
			out.WriteString(template.HTMLEscapeString(fmt.Sprint(values[i])))
		}
	}
	return template.HTML(out.String()) //nolint:gosec // every piece was escaped
}

// Plain is the same for attributes, which the template escapes itself.
func (f *frame) Plain(text string, values ...any) string {
	shown := f.translated(text)
	for _, value := range values {
		shown = strings.Replace(shown, "{}", fmt.Sprint(value), 1)
	}
	return shown
}

// Known translates a word if there is a translation. Others come from a tool.
func (f *frame) Known(text string) string { return f.translated(text) }

// Say is a text that the service also writes elsewhere, such as the steps of a review.
func (f *frame) Say(text string, values ...any) string {
	return texts.New(map[string]string{"de": "German", "en": "English"}[f.Language], nil).Say(text, values...)
}

// Number with separators for thousands.
func (f *frame) Number(value any) string { return f.digits(toFloat(value), 0) }

// Money in dollars.
func (f *frame) Money(value float64) string { return f.digits(value, 2) + " $" }

// Cents are an amount as the coordinator compares it with an estimate: rounded to cents, and never nothing.
func (f *frame) Cents(value float64) string {
	return fmt.Sprintf("%.2f", max(1, math.Floor(value*100+0.5+1e-6))/100)
}

// Exact is a number for a form.
func (f *frame) Exact(value float64) string { return strconv.FormatFloat(value, 'f', -1, 64) }

func toFloat(value any) float64 {
	switch one := value.(type) {
	case int:
		return float64(one)
	case int64:
		return float64(one)
	case float64:
		return one
	}
	return 0
}

func (f *frame) digits(value float64, after int) string {
	text := strconv.FormatFloat(math.Abs(value), 'f', after, 64)
	whole, rest, _ := strings.Cut(text, ".")
	for at := len(whole) - 3; at > 0; at -= 3 {
		whole = whole[:at] + "," + whole[at:]
	}
	if rest != "" {
		whole += "." + rest
	}
	if f.Language == "de" {
		whole = strings.NewReplacer(",", ".", ".", ",").Replace(whole)
	}
	if value < 0 {
		whole = "-" + whole
	}
	return whole
}

// Time in the time zone of the page, for today without the day.
func (f *frame) Time(at any) string {
	var shown time.Time
	switch one := at.(type) {
	case time.Time:
		shown = one.Local()
	case *time.Time:
		if one == nil {
			return ""
		}
		shown = one.Local()
	}
	if shown.Format(time.DateOnly) == f.now.Local().Format(time.DateOnly) {
		return shown.Format("15:04")
	}
	if f.Language == "de" {
		return shown.Format("02.01.2006 15:04")
	}
	return shown.Format("2006-01-02 15:04")
}

// Day such as 2027-01-31, in short.
func (f *frame) Day(day string) string {
	at, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return day
	}
	if f.Language == "de" {
		return at.Format("02.01.")
	}
	return at.Format("Jan 2")
}

// Of is the second half of "3 $ of 6 $".
func (f *frame) Of(limit float64) template.HTML {
	_, rest, _ := strings.Cut(f.translated("{} of {}"), "{}")
	return template.HTML(template.HTMLEscapeString(strings.Replace(rest, "{}", f.Money(limit), 1))) //nolint:gosec // escaped
}

// Left says how long the window still lasts: for the month only the days of the calendar, until its last hours.
//
// @relation(REV-093, scope=function)
func (f *frame) Left(window view.Limit) string {
	resets, now := window.Resets.Local(), f.now.Local()
	date := func(at time.Time) time.Time { return time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, time.UTC) }
	if days := int(date(resets).Sub(date(now)).Hours() / 24); window.Name == "month" && days != 0 {
		unit := "{} days"
		if days == 1 {
			unit = "{} day"
		}
		return f.Plain("(in {})", f.Plain(unit, days))
	}
	minutes := max(1, int(math.Ceil(resets.Sub(now).Minutes())))
	shown := fmt.Sprintf("%dm", minutes%60)
	if minutes >= 60 {
		shown = fmt.Sprintf("%dh %s", minutes/60%24, shown)
	}
	if minutes >= 24*60 {
		shown = fmt.Sprintf("%dd %s", minutes/60/24, shown)
	}
	return f.Plain("(in {})", shown)
}

// Tunnel is the drawing of a limit.
func (f *frame) Tunnel(limit view.Limit) template.HTML {
	share := 1.0
	if limit.Limit > 0 {
		share = limit.Used / limit.Limit
	}
	return tunnel(share)
}

// AnyHard says whether one of these limits is a hard one.
func (p page) AnyHard() bool {
	limits, _ := p.X.([]view.Limit)
	return slices.ContainsFunc(limits, func(one view.Limit) bool { return one.Hard })
}

// JobLink with the name of its pull request or repository.
func (f *frame) JobLink(job view.Job) template.HTML {
	link := template.HTML(fmt.Sprintf(`<a href="/jobs/%d">%s</a>`, job.ID, template.HTMLEscapeString(nameOf(job.Repository, job.Number)))) //nolint:gosec // escaped
	if job.Number != 0 {
		return link
	}
	return f.T("{}, whole repository", link)
}

// Waits says in one sentence what a job in the queue waits for.
func (f *frame) Waits(job view.Job) template.HTML {
	at := f.Time(job.Ready)
	switch job.WaitsFor {
	case view.ForBatch:
		return f.T("In the Batch API since {}, at half the price.", f.Time(job.Batched))
	case view.ForConflict:
		return f.T("Waits until the merge conflict is resolved.")
	case view.ForLimit:
		return f.T("Waits for a limit until {}: {}", at, job.Reason)
	case view.ForAttempt:
		return f.T("An attempt failed. The next one comes at {}: {}", at, job.Reason)
	case view.ForReason:
		return f.T("Waits until {}: {}", at, job.Reason)
	case view.ForStart:
		return f.T("Starts at {}", at)
	case view.ForPushes:
		return f.T("Waits for further pushes until {}.", at)
	}
	return f.T("Waits for its turn.")
}

// Candidates of a review that runs.
//
// @relation(REV-951, scope=function)
func (f *frame) Candidates(steps *view.Steps) string {
	count := steps.Found + steps.Dropped
	switch {
	case count == 0:
		return ""
	case steps.Decided:
		return f.Say("Candidates: {}, dropped: {}", count, steps.Dropped)
	}
	return f.Say("Candidates so far, before the counter-check: {}", count)
}

// counted findings of one severity.
type counted struct {
	Name  string
	Count int
}

// Levels of a review, the heaviest first.
func (f *frame) Levels(levels map[string]int) (found []counted) {
	for _, name := range append(slices.Clone(publish.Severities), cleanCode) {
		if levels[name] > 0 {
			found = append(found, counted{name, levels[name]})
		}
	}
	return found
}

const cleanCode = "clean_code"

// NeedLink leads to what needs a person.
func (f *frame) NeedLink(need view.Need) template.HTML {
	address := addressOf(need.Repository)
	if need.Job != 0 {
		address = fmt.Sprintf("/jobs/%d", need.Job)
	}
	return template.HTML(`<a href="` + template.HTMLEscapeString(address) + `">` + template.HTMLEscapeString(nameOf(need.Repository, need.Number)) + `</a>`) //nolint:gosec // escaped
}

func (f *frame) isPartlySettled(need view.Need) (all int, partly bool) {
	for _, count := range need.Levels {
		all += count
	}
	return all, need.Pending != nil && *need.Pending < all
}

// NeedMark shows how heavy the findings are, if all of them are open. The service only stores how many are settled.
func (f *frame) NeedMark(need view.Need) template.HTML {
	if _, partly := f.isPartlySettled(need); partly {
		return marks["alert"]
	}
	for _, level := range publish.Severities {
		if need.Levels[level] > 0 {
			return layers(level)
		}
	}
	return layers("medium")
}

// NeedCounts stands before the title of the pull request.
func (f *frame) NeedCounts(need view.Need) string {
	if all, partly := f.isPartlySettled(need); partly {
		return f.Plain("{} of {} findings are still open", *need.Pending, all) + ": "
	}
	var counts []string
	for _, level := range publish.Severities {
		if need.Levels[level] > 0 && publish.Blocks(level) {
			counts = append(counts, fmt.Sprintf("%d %s", need.Levels[level], f.translated(level)))
		}
	}
	if len(counts) == 0 {
		return ""
	}
	return strings.Join(counts, ", ") + ": "
}

// SomeNames of unknown settings.
func (f *frame) SomeNames(entries []view.Entry) template.HTML {
	shown := []string{}
	for _, one := range entries[:min(len(entries), someNames)] {
		shown = append(shown, "<code>"+template.HTMLEscapeString(one.Name)+"</code>")
	}
	if more := len(entries) - someNames; more > 0 {
		shown = append(shown, string(f.T("{} more", more)))
	}
	return template.HTML(strings.Join(shown, ", ")) //nolint:gosec // escaped
}

type unknownEntries struct {
	Text    string
	Entries []view.Entry
	Unclear bool // whether one of them stands under approve
}

var aboutApproval = regexp.MustCompile(`^(review\.)?approve\b`)

func unclear(entries []view.Entry) bool {
	return slices.ContainsFunc(entries, func(one view.Entry) bool { return aboutApproval.MatchString(one.Name) })
}

// OwnUnknown are entries of the settings of the service.
//
// @relation(REV-136, scope=function)
func (f *frame) OwnUnknown(entries []view.Entry) unknownEntries {
	return unknownEntries{"The service does not know these entries in clawdigger.yml and leaves them out. Either they are misspelt, or they " +
		"need a newer version of the service. A restriction that is misspelt does not hold.", entries, unclear(entries)}
}

// ItsUnknown are entries of the settings of a repository.
//
// @relation(REV-136, scope=function)
func (f *frame) ItsUnknown(entries []view.Entry) unknownEntries {
	return unknownEntries{"The service does not know these entries in the settings of the repository and leaves them out. Either they are " +
		"misspelt, or they need a newer version of the service.", entries, unclear(entries)}
}

// Author of a command.
func (f *frame) Author(one view.Command) string {
	switch {
	case one.Author == store.WebPage || one.Author == store.AccessToken:
		return f.translated(one.Author)
	case one.Author != "":
		return one.Author
	case one.Command == "":
		return "ClawDigger"
	}
	return f.translated("not recorded")
}

// Depth of a review.
func (f *frame) Depth(deep bool) string {
	if deep {
		return "Deep"
	}
	return "Standard"
}

// WholeState says how the review of a whole repository does.
func (f *frame) WholeState(job view.Job) string {
	text := f.translated(job.State)
	if job.State == "waiting" {
		if text += " " + f.Plain("from {}", f.Time(job.Ready)); job.WaitsFor == view.ForStart {
			text = f.Plain("Starts at {}", f.Time(job.Ready))
		}
	}
	if job.Whole.Batch {
		text += ", " + f.Plain("with the Batch API")
	}
	if job.Whole.FinishBy != nil {
		text += ", " + f.Plain("finished by about {}", f.Time(job.Whole.FinishBy))
	}
	if job.Reason != "" {
		text += ": " + job.Reason
	}
	return text
}

// ReviewedTitle counts the repositories.
func (f *frame) ReviewedTitle(all *view.Repositories) string {
	paused := 0
	for _, one := range all.Active {
		if one.Paused != nil {
			paused++
		}
	}
	first, second := f.Plain("{} repositories are reviewed", len(all.Active)-paused), f.Plain("{} are paused", paused)
	switch len(all.Active) - paused {
	case 0:
		first = f.Plain("No repository is reviewed")
	case 1:
		first = f.Plain("1 repository is reviewed")
	}
	switch paused {
	case 0:
		second = f.Plain("none is paused")
	case 1:
		second = f.Plain("1 is paused")
	}
	return first + ", " + second
}

// Level of a right.
func (f *frame) Level(level string) string {
	return f.translated(map[string]string{"read": "Read", "write": "Read and write"}[level] + map[bool]string{true: "No access"}[level == "none"])
}

// Budget of a token, and what it has cost, also if somebody has taken the budget away.
//
// @relation(REV-100, scope=function)
func (f *frame) Budget(token view.Token) string {
	if token.Budget == 0 && token.Spent == 0 {
		return f.translated("none")
	}
	joined := func(value float64) string { return strings.ReplaceAll(f.Money(value), " ", "\u00a0") }
	return f.Plain("{} of {} this month", joined(token.Spent), joined(token.Budget))
}

// Blob is the address of a file at the commit of a review.
func (p page) Blob(path string) string {
	parts := strings.Split(path, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return p.blob + "/" + strings.Join(parts, "/")
}

// principle of clean code behind a remark, with a page that explains it.
type principle struct{ Name, Address string }

// Principle stands before the title of a remark, or there is none.
func (p page) Principle(found publish.Finding) *principle {
	name, address := found.PrinciplePage(p.Language == "de")
	if name == "" {
		return nil
	}
	return &principle{name, address}
}

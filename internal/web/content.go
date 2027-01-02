package web

import (
	"cmp"
	"encoding/json"
	"fmt"
	"html/template"
	"maps"
	"slices"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/publish"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/report"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/rights"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/texts"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/view"
)

// The data of each page, as its template needs them.

type neededContent struct {
	First, Rest []view.Need
	AnyBlocking bool
	NeedDays    int
}

type overviewContent struct {
	*neededContent
	Overview        *view.Overview
	Service, People template.HTML
}

// overview says what the service does and how many things need a person, each in one sentence.
//
// @relation(REV-040, REV-950, scope=function)
func (f *frame) overview(o *view.Overview) overviewContent {
	needs := &neededContent{First: o.Needs[:min(len(o.Needs), firstOnes)], NeedDays: view.NeedDays,
		AnyBlocking: slices.ContainsFunc(o.Needs, func(one view.Need) bool { return one.Kind == view.Blocking })}
	needs.Rest = o.Needs[len(needs.First):]
	content := overviewContent{neededContent: needs, Overview: o, People: f.T("{} things need a person.", len(o.Needs))}
	known := []string{"Nothing needs a person.", "One thing needs a person.", "Two things need a person.", "Three things need a person.", "Four things need a person."}
	if len(o.Needs) < len(known) {
		content.People = f.T(known[len(o.Needs)])
	}
	switch {
	case o.LastActive == nil:
		content.Service = f.T("The service has not asked GitHub yet.")
	case !o.IsAlive:
		content.Service = f.T("The service does not answer.")
	case len(o.Running) > 0:
		content.Service = f.T("Reviews are running.")
	case len(o.Waiting) > 0:
		content.Service = f.T("Reviews are waiting.")
	default:
		content.Service = f.T("Nothing is running.")
	}
	return content
}

type repositoryContent struct {
	Page       *view.RepositoryPage
	Repository view.Repository
	IsOlder    bool
}

type fact struct {
	Name  string
	Value template.HTML
}

type filter struct {
	Kind, Name string
	Count      int
}

type told struct{ Name, State, Note string }

type link struct {
	Address string
	Text    string
}

// foundContent is a finding with what the template asks for.
type foundContent struct {
	publish.Finding
	Confidential bool
}

type jobContent struct {
	Job               view.Job
	Name              string
	Lines             int
	At                any
	Review            *publish.Review
	Verdict           string
	Blocking, Defects int
	Filters           []filter
	Show              string
	Chosen            []foundContent
	Guide             *publish.Described
	Facts             []fact
	Criteria          []told
	Messages          []report.Message
	OnPlatform        *view.OnPlatform
	Links             []link
}

func kindOf(found publish.Finding) string {
	if found.Kind == "defect" {
		return found.Severity
	}
	return cleanCode
}

// job prepares a review. show: only findings of this severity, or clean_code.
//
// @relation(REV-040, REV-953, scope=function)
func (f *frame) job(data *view.JobPage, show string) (*jobContent, error) {
	job := data.Job
	content := &jobContent{Job: job, Name: nameOf(job.Repository, job.Number), Lines: data.Lines, At: data.At, OnPlatform: data.OnPlatform}
	if job.Number == 0 {
		content.Name = f.Plain("{}, whole repository", job.Repository)
	}
	f.blob = f.URL + inPath(strings.Split(job.Repository, "/")...) + "/blob/" + job.Head
	if !data.HasReview {
		return content, nil
	}
	var review struct {
		publish.Review
		Verdict string
	}
	if err := json.Unmarshal(data.Data, &review); err != nil {
		return nil, fmt.Errorf("the review is not readable: %w", err)
	}
	content.Review, content.Verdict = &review.Review, review.Verdict
	if data.Guide != nil {
		if err := json.Unmarshal(data.Guide, &content.Guide); err != nil {
			return nil, fmt.Errorf("the guide is not readable: %w", err)
		}
	}
	f.choose(content, show)
	f.facts(content, data)
	t := texts.New(map[string]string{"de": "German", "en": "English"}[f.Language], nil)
	for _, one := range review.Criteria {
		if name, state, note := one.Told(t); name != "" {
			content.Criteria = append(content.Criteria, told{name, state, note})
		}
	}
	for _, one := range review.Reports {
		for _, raw := range one.Messages {
			var message report.Message
			if err := json.Unmarshal(raw, &message); err != nil {
				return nil, err
			}
			content.Messages = append(content.Messages, message)
		}
	}
	f.links(content)
	return content, nil
}

// choose findings, the heaviest first. The filters are links, so they work without scripts.
func (f *frame) choose(content *jobContent, show string) {
	kinds, counts := append(slices.Clone(publish.Severities), cleanCode), map[string]int{}
	found := slices.Clone(content.Review.Findings)
	for _, one := range found {
		counts[kindOf(one)]++
		if one.Kind == "defect" {
			content.Defects++
			if publish.Blocks(one.Severity) {
				content.Blocking++
			}
		}
	}
	if counts[show] == 0 {
		show = ""
	}
	content.Show = show
	place := func(one publish.Finding) int {
		if at := slices.Index(kinds, kindOf(one)); at >= 0 {
			return at
		}
		return len(kinds)
	}
	slices.SortStableFunc(found, func(a, b publish.Finding) int { return cmp.Compare(place(a), place(b)) })
	for _, one := range found {
		if show == "" || show == kindOf(one) {
			content.Chosen = append(content.Chosen, foundContent{one, one.Confidential()})
		}
	}
	names := map[string]string{"critical": "Critical", "high": "High", "medium": "Medium", "low": "Low", cleanCode: "Clean code"}
	content.Filters = []filter{{"", "All", len(found)}}
	for _, kind := range kinds {
		if counts[kind] > 0 {
			content.Filters = append(content.Filters, filter{kind, names[kind], counts[kind]})
		}
	}
}

func (f *frame) facts(content *jobContent, data *view.JobPage) {
	usage := content.Review.Usage
	escaped := func(text string) template.HTML { return template.HTML(template.HTMLEscapeString(text)) } //nolint:gosec // escaped
	content.Facts = []fact{{"This review", "<strong>" + escaped(f.Money(content.Job.Cost)) + "</strong>"}, {"Model", escaped(data.Model)},
		{"Input tokens", escaped(f.Number(usage.Input + usage.CacheWrite + usage.CacheRead))}, {"of them cached", escaped(f.Number(usage.CacheRead))},
		{"Output tokens", escaped(f.Number(usage.Output))}, {"Commit", "<code>" + escaped(content.Job.Head[:min(len(content.Job.Head), 12)]) + "</code>"}}
	if content.Job.Number == 0 {
		parts := f.T("{} of {}", content.Review.Parts.Done, content.Review.Parts.Total)
		if content.Review.Ended != "" {
			parts += " (" + escaped(content.Review.Ended) + ")"
		}
		content.Facts = append(content.Facts, fact{"Parts", parts})
	}
}

// links to where the findings of a whole repository stand.
//
// @relation(REV-053, scope=function)
func (f *frame) links(content *jobContent) {
	on := content.OnPlatform
	if on == nil {
		return
	}
	where := f.URL + inPath(strings.Split(content.Job.Repository, "/")...)
	if on.Issue != 0 {
		content.Links = append(content.Links, link{fmt.Sprintf("%s/issues/%d", where, on.Issue), f.Plain("Issue {}", on.Issue)})
	}
	for _, draft := range on.Drafts {
		content.Links = append(content.Links, link{draft, f.Plain("Draft of a security advisory")})
	}
	switch on.State {
	case "waiting":
		text := f.Plain("is being written")
		if on.Reason != "" {
			text += ": " + on.Reason
		}
		content.Links = append(content.Links, link{"", text})
	case "done":
	default:
		content.Links = append(content.Links, link{"", f.Plain("could not be written") + ": " + on.Reason})
	}
}

// The page with the cost ----------------------------------------------------------------------------------------------------

type chartLine struct {
	Y     string
	Value float64
}

type chartBar struct {
	Day                 string
	Cost                float64
	Slot, SlotWidth     string
	X, Y, Width, Height string // in percent, no height: nothing was spent
	Label               bool
	LabelAt, Anchor     string
}

type chart struct {
	Lines []chartLine
	Bars  []chartBar
	Most  view.DayCost
}

type piece struct {
	Colour   int
	X, Width string
}

type share struct {
	Name   string
	Cost   float64
	Pieces []piece
	Told   []string
}

type costContent struct {
	Cost        *view.Cost
	Title       string
	First, Last string
	Chart       *chart
	Used        []view.DayCost // the newest first
	ByModel     bool
	Legend      []string
	Shares      []share
	Total       view.ModelCost
}

const colours = 3 // models with a colour of their own in the diagram of the cost per repository

// @relation(REV-040, scope=function)
func (f *frame) cost(data *view.Cost, byModel bool) costContent {
	content := costContent{Cost: data, First: data.Days[0].Day, Last: data.Days[len(data.Days)-1].Day, ByModel: byModel}
	all := 0.0
	for _, day := range slices.Backward(data.Days) {
		if all += day.Cost; day.Cost > 0 {
			content.Used = append(content.Used, day)
		}
	}
	for _, one := range data.Models {
		content.Total.Input, content.Total.Output = content.Total.Input+one.Input, content.Total.Output+one.Output
	}
	content.Total.Cost = all
	content.Title = f.whereto(data.Models, all)
	slices.SortStableFunc(data.Models, func(a, b view.ModelCost) int { return cmp.Compare(b.Cost, a.Cost) })
	if all > 0 {
		content.Chart = drawChart(data.Days)
		content.Shares, content.Legend = f.shares(data.Models, byModel)
	}
	return content
}

// whereto is the result in one sentence.
func (f *frame) whereto(models []view.ModelCost, all float64) string {
	if all == 0 {
		return f.Plain("No cost in the last {} days", view.CostDays)
	}
	sums := map[string]float64{}
	for _, one := range models {
		if one.Cost > 0 {
			sums[one.Repository] += one.Cost
		}
	}
	names := slices.Sorted(maps.Keys(sums))
	largest := slices.MaxFunc(names, func(a, b string) int { return cmp.Compare(sums[a], sums[b]) })
	if len(names) == 1 {
		return f.Plain("{} in {} days, all of it for {}", f.Money(all), view.CostDays, largest)
	}
	return f.Plain("{} in {} days, {}\u00a0% of it for {}", f.Money(all), view.CostDays, f.Number(100*sums[largest]/all), largest)
}

// step is a round distance between the lines, so that there are at most five.
func step(high float64) float64 {
	found := 0.1
	for i := 0; high > 5*found && i < 15; i++ {
		found *= []float64{2, 2.5, 2}[i%3]
	}
	return found
}

// drawChart gives all places as percentages, so the diagram fits every width without smaller letters.
func drawChart(days []view.DayCost) *chart {
	percent := func(value float64) string { return fmt.Sprintf("%.2f", value) }
	drawn := &chart{Most: slices.MaxFunc(days, func(a, b view.DayCost) int { return cmp.Compare(a.Cost, b.Cost) })}
	distance := step(drawn.Most.Cost)
	high, count := distance, 1
	for ; high < drawn.Most.Cost; count++ {
		high += distance
	}
	slot, scale := 100/float64(len(days)), 100/high
	for line := range count + 1 {
		drawn.Lines = append(drawn.Lines, chartLine{fmt.Sprintf("%.1f", 100-float64(line)*distance*scale), float64(line) * distance})
	}
	last := len(days) - 1
	for number, day := range days {
		at := float64(number)
		bar := chartBar{Day: day.Day, Cost: day.Cost, Slot: percent(at * slot), SlotWidth: percent(slot), Label: (last-number)%7 == 0, LabelAt: percent((at + .5) * slot), Anchor: "middle"}
		if day.Cost > 0 {
			tall := max(day.Cost*scale, 0.5) // even the smallest one stays visible
			bar.X, bar.Y, bar.Width, bar.Height = percent(at*slot+0.15), percent(100-tall), percent(slot-0.3), percent(tall)
		}
		if number == last {
			bar.LabelAt, bar.Anchor = "100", "end"
		}
		drawn.Bars = append(drawn.Bars, bar)
	}
	return drawn
}

// shares has one bar per repository, divided by model, or one per model. The table below has the same numbers.
func (f *frame) shares(costs []view.ModelCost, byModel bool) (found []share, legend []string) {
	models := map[string]float64{}
	for _, one := range costs {
		if one.Cost > 0 {
			models[one.Model] += one.Cost
		}
	}
	paid := slices.Sorted(maps.Keys(models))
	slices.SortStableFunc(paid, func(a, b string) int { return cmp.Compare(models[b], models[a]) })
	// More colours would be hard to tell apart. In the order of their names, the colours stay when the same models change places
	// by cost. They can only change when a model joins or leaves the named ones.
	named := slices.Clone(paid[:min(len(paid), colours)])
	slices.Sort(named)
	slices.Reverse(named)
	names := slices.Clone(named)
	if len(paid) > colours {
		names = append(names, f.Plain("Other models"))
	}
	bars := map[string][]float64{}
	for _, one := range costs {
		if one.Cost <= 0 {
			continue
		}
		name, place := one.Repository, slices.Index(named, one.Model)
		if byModel {
			name = one.Model
		}
		if place < 0 {
			place = colours
		}
		if bars[name] == nil {
			bars[name] = make([]float64, len(names))
		}
		bars[name][place] += one.Cost
	}
	most := 0.0
	for _, name := range slices.Sorted(maps.Keys(bars)) {
		one := share{Name: name}
		for _, cost := range bars[name] {
			one.Cost += cost
		}
		most = max(most, one.Cost)
		one.Told = []string{name + ": " + f.Money(one.Cost)}
		for place, cost := range bars[name] {
			if cost > 0 && !byModel {
				one.Told = append(one.Told, names[place]+": "+f.Money(cost))
			}
		}
		found = append(found, one)
	}
	slices.SortStableFunc(found, func(a, b share) int { return cmp.Compare(b.Cost, a.Cost) })
	for i := range found {
		x := 0.0
		for place, cost := range bars[found[i].Name] {
			if cost > 0 {
				wide := max(cost*100/most, 0.5)
				found[i].Pieces = append(found[i].Pieces, piece{place, fmt.Sprintf("%.2f", x), fmt.Sprintf("%.2f", wide)})
				x += wide
			}
		}
	}
	if len(names) > 1 && !byModel {
		legend = names
	}
	return found, legend
}

// The pages with access tokens ----------------------------------------------------------------------------------------------

const (
	usualDays = 90
)

type choice struct {
	Name   string
	Chosen bool
}

type tokenContent struct {
	All                         *view.Tokens
	Token                       *view.Token // to change, or with the usual rights for a new one
	Error                       bool
	Choices                     []choice
	Levels                      []string
	MaxDays, MaxBudget, MaxName int
	Days                        int
	Secret                      string
}

// tokens of a person. One that is changed may keep a repository that is no longer active.
//
// @relation(REV-095, REV-098, scope=function)
func tokens(all *view.Tokens, chosen *view.Token, failed bool) tokenContent {
	content := tokenContent{All: all, Token: chosen, Error: failed, Levels: rights.Levels, MaxDays: rights.MaxDays, MaxBudget: rights.MaxBudget, MaxName: rights.MaxName, Days: usualDays}
	if chosen == nil {
		content.Token = &view.Token{API: "read", MCP: "read", Everywhere: true}
	}
	names := slices.Clone(all.Repositories)
	for _, name := range content.Token.Repositories {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	for _, name := range names {
		content.Choices = append(content.Choices, choice{name, slices.Contains(content.Token.Repositories, name)})
	}
	return content
}

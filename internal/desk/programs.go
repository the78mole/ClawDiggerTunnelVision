package desk

// What programs get to see, each time for the holder of one access token. This is the only place that decides about it.
//
// @relation(REV-094, scope=file)

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/life"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/money"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/publish"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/report"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/rights"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/version"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/view"
)

// dollars with four digits after the point, which is enough to add them up.
func dollars(amount money.Money) float64 {
	return math.Round(float64(amount)/float64(money.Dollar)*1e4) / 1e4
}

// firstDay is when the first of so many days began, today included, in the time zone of the service.
func (d *Desk) firstDay(days int) time.Time {
	now := d.now().Local()
	return time.Date(now.Year(), now.Month(), now.Day()-days+1, 0, 0, 0, 0, time.Local)
}

func known(at time.Time) *time.Time {
	if at.IsZero() {
		return nil
	}
	at = at.UTC()
	return &at
}

// pull is the number of a pull request, or nil for a whole repository.
func pull(number int) *int {
	if number == 0 {
		return nil
	}
	return &number
}

// plain is the reason of a job as people read it, without the mark for limits.
func plain(reason string) string { return strings.TrimPrefix(reason, store.LimitMark) }

func (d *Desk) limits(ctx context.Context) ([]view.Limit, error) {
	limits, err := store.LimitsOf(d.settings.Limits)
	if err != nil {
		return nil, err
	}
	windows, err := d.store.Windows(ctx, limits, d.now())
	shown := make([]view.Limit, 0, len(windows))
	for _, one := range windows {
		shown = append(shown, view.Limit{Name: one.Name, Limit: dollars(one.Amount), Used: dollars(one.Used), Resets: known(one.Resets), Hard: one.Hard})
	}
	return shown, err
}

func (d *Desk) status(ctx context.Context, token store.Token) (*view.Status, error) {
	last, alive, err := life.IsAlive(ctx, d.store, d.settings.PollSeconds, d.now())
	if err != nil {
		return nil, err
	}
	shown := &view.Status{Version: version.Number, Alive: alive, LastActive: known(last), Queue: []view.Waiting{}}
	if shown.Limits, err = d.limits(ctx); err != nil {
		return nil, err
	}
	queue, err := d.store.Queue(ctx)
	if err != nil {
		return nil, err
	}
	for _, job := range queue {
		if rights.MaySee(token, job.RepositoryID) {
			shown.Queue = append(shown.Queue, view.Waiting{ID: job.ID, Repository: job.Repository, PullRequest: pull(job.Number), Title: job.Title,
				State: stateOf(job), Reason: plain(job.Reason), Next: job.Ready.UTC(), Deep: job.Deep})
		}
	}
	spent, err := d.spent(ctx, token)
	shown.Token = view.TokenState{Name: token.Name, API: token.API, MCP: token.MCP, Ends: token.Until.UTC(), Budget: dollars(token.Budget), Used: dollars(spent)}
	return shown, err
}

// stateOf a job. One that waits for an answer in a batch has a word of its own.
func stateOf(job store.Row) string {
	if job.State == "waiting" && !job.Batched.IsZero() && !strings.HasPrefix(job.Reason, store.LimitMark) {
		return "batch"
	}
	return job.State
}

// reachable are the repositories that somebody can know of: active ones, those of the GitHub App, and those with a cost. One of
// the settings that nobody has ever reached is there, too, or a typing error would never be seen. It has no number.
func (d *Desk) reachable(ctx context.Context) ([]store.Known, map[int64]store.Total, error) {
	all, err := d.store.AllKnown(ctx, d.settings.URL)
	if err != nil {
		return nil, nil, err
	}
	for _, name := range d.settings.Repositories {
		if !slices.ContainsFunc(all, func(one store.Known) bool { return strings.EqualFold(one.Name, name) }) {
			all = append(all, store.Known{Name: name})
		}
	}
	totals, err := d.store.Totals(ctx, d.firstDay(view.CostDays))
	return slices.DeleteFunc(all, func(one store.Known) bool {
		_, has := totals[one.ID]
		return !has && !one.Access && !d.isActive(one)
	}), totals, err
}

func (d *Desk) isActive(about store.Known) bool {
	return about.IsActive() || d.repositories.IsFixed(about.Name)
}

func (d *Desk) publishes(about store.Known) bool {
	if d.repositories.IsFixed(about.Name) {
		return slices.Contains(d.settings.Publish, about.Name)
	}
	return about.IsActive() && about.Choice == store.Publish
}

func (d *Desk) repositoriesFor(ctx context.Context, token store.Token) ([]view.RepositoryState, error) {
	all, totals, err := d.reachable(ctx)
	if err != nil {
		return nil, err
	}
	shown := []view.RepositoryState{}
	for _, one := range all {
		if !rights.MaySee(token, one.ID) {
			continue
		}
		total := totals[one.ID]
		state := view.RepositoryState{Name: one.Name, Active: d.isActive(one), Paused: known(one.Paused), Writes: d.publishes(one), Reviews: total.Reviews,
			Cost: dollars(total.Cost), Recent: dollars(total.Recent)}
		if job, err := d.openWhole(ctx, one.ID); err != nil {
			return nil, err
		} else if job != nil {
			state.FullReview = &view.FullReview{ID: job.ID, State: job.State, Deep: job.Deep, Estimate: math.Round(job.Whole.Estimate*100) / 100}
			if job.Whole.IsCounting {
				state.FullReview.State = "counting"
			}
		}
		shown = append(shown, state)
	}
	return shown, nil
}

// question of a program about a list of reviews.
type question struct {
	repository string
	pull       int // -1: all
	before     int64
	count      int
}

func (d *Desk) reviews(ctx context.Context, token store.Token, asked question) (*view.Reviews, error) {
	among := token.Repositories
	if token.Everywhere {
		among = nil
	} else if among == nil {
		among = []int64{}
	}
	if asked.repository != "" {
		about, err := d.seen(ctx, token, asked.repository)
		if err != nil {
			return nil, err
		}
		among = []int64{about.ID}
	}
	rows, err := d.store.Ended(ctx, asked.before, among, asked.pull, asked.count+1)
	if err != nil {
		return nil, err
	}
	shown := &view.Reviews{Reviews: []view.ReviewSummary{}}
	for _, row := range rows[:min(len(rows), asked.count)] {
		one := view.ReviewSummary{ID: row.ID, Repository: row.Repository, PullRequest: pull(row.Number), Title: row.Title, State: row.State, Reason: plain(row.Reason),
			Cost: dollars(row.Cost), At: row.At.UTC()}
		if row.Verdict != "" {
			one.Verdict, one.Lines = &row.Verdict, &row.Lines
			if mayReadFindings(token, row) {
				one.Findings = &row.Findings
			}
		}
		shown.Reviews = append(shown.Reviews, one)
	}
	if len(rows) > asked.count {
		shown.NextBefore = &shown.Reviews[len(shown.Reviews)-1].ID
	}
	return shown, nil
}

// seen gives a repository by its name, if this token may see it.
func (d *Desk) seen(ctx context.Context, token store.Token, name string) (store.Known, error) {
	all, _, err := d.reachable(ctx)
	if err != nil {
		return store.Known{}, err
	}
	for _, one := range all {
		if strings.EqualFold(one.Name, name) && rights.MaySee(token, one.ID) {
			return one, nil
		}
	}
	return store.Known{}, missing
}

// mayReadFindings also if they are confidential. Without that right, a token only gets them from reviews of pull requests that
// stand on the platform anyway. The issue for a whole repository does not contain them.
//
// @relation(REV-096, scope=function)
func mayReadFindings(token store.Token, job store.Row) bool {
	return token.Security || job.Number != 0 && job.IsWritten
}

// @relation(REV-096, scope=function)
func (d *Desk) reviewFor(ctx context.Context, token store.Token, number int64) (*view.ReviewDetails, error) {
	job, err := d.store.Row(ctx, number)
	if errors.Is(err, store.ErrUnknown) || err == nil && (job.State == "before" || !rights.MaySee(token, job.RepositoryID)) {
		return nil, missing
	} else if err != nil {
		return nil, err
	}
	shown := &view.ReviewDetails{ID: job.ID, Repository: job.Repository, PullRequest: pull(job.Number), Title: job.Title, Commit: job.Head, State: stateOf(job),
		Reason: plain(job.Reason), Deep: job.Deep, Created: job.Created.UTC(), Cost: dollars(job.Cost), Findings: []view.Finding{}, Fixed: []view.Finding{},
		Dropped: []view.Finding{}, Analysers: []view.Analyser{}, LeftOut: []string{}}
	if d.settings.WebAddress != "" {
		address := d.settings.WebAddress + "/jobs/" + strconv.FormatInt(job.ID, 10)
		shown.WebPage = &address
	}
	data, _, err := d.store.ReviewData(ctx, number)
	if errors.Is(err, store.ErrUnknown) {
		return shown, nil
	} else if err != nil {
		return nil, err
	}
	var review publish.Review
	if err := json.Unmarshal(data, &review); err != nil {
		return nil, err
	}
	shown.Verdict, shown.Model, shown.Lines, shown.Finished = &job.Verdict, &job.Model, &job.Lines, known(job.At)
	shown.LeftOut = append(shown.LeftOut, review.LeftOut...)
	if job.Number == 0 {
		shown.Parts = &view.Parts{Done: review.Parts.Done, Total: review.Parts.Total}
	}
	add := func(to *[]view.Finding, found publish.Finding, reason string, mayRead bool) {
		secret := found.Confidential()
		if secret && !mayRead {
			shown.HiddenFindings = true
			return
		}
		*to = append(*to, view.Finding{Kind: found.Kind, Severity: found.Severity, Title: found.Title, Text: found.Text, Path: found.Path, Line: found.Line, Rule: found.Rule,
			Confidential: secret, Reason: reason})
	}
	// These stand on the platform anyway. Of what was left out, only titles do, and of the messages only how many there are.
	mayRead := mayReadFindings(token, job)
	for _, one := range review.Findings {
		add(&shown.Findings, one, "", mayRead)
	}
	for _, one := range review.Fixed {
		add(&shown.Fixed, one.Finding, one.Reason, mayRead)
	}
	for _, one := range review.Dropped {
		add(&shown.Dropped, one.Finding, one.Reason, token.Security)
	}
	for _, one := range review.Reports {
		analyser := view.Analyser{Name: one.Tool, State: one.State, Files: one.Files}
		if token.Security {
			analyser.Messages = []view.Message{}
		}
		for _, raw := range one.Messages {
			var message report.Message
			if err := json.Unmarshal(raw, &message); err != nil {
				return nil, err
			}
			if token.Security {
				analyser.Messages = append(analyser.Messages, view.Message{Path: message.Path, Line: message.Line, Rule: message.Rule, Text: message.Text})
			} else if isSecret(message) {
				shown.HiddenFindings = true
			}
		}
		shown.Analysers = append(shown.Analysers, analyser)
	}
	return shown, nil
}

// isSecret is the same question as Confidential for a message of an analyser. A "no" is not certain.
//
// @relation(REV-096, scope=function)
func isSecret(message report.Message) bool {
	return publish.Finding{Kind: "defect", Analyser: message.Tool, Rule: message.Rule, Text: message.Text}.Confidential()
}

// consumption of some days in the repositories that somebody may see.
func (d *Desk) consumption(ctx context.Context, days int, maySee func(repository int64) bool) (*view.Consumption, error) {
	payments, err := d.store.Payments(ctx, d.firstDay(days))
	if err != nil {
		return nil, err
	}
	type group struct{ repository, model string }
	perDay, perModel, all := map[string]money.Money{}, map[group]*view.ModelCost{}, money.Money(0)
	paid := map[group]money.Money{}
	for _, one := range payments {
		if !maySee(one.Repository) {
			continue
		}
		perDay[one.At.Local().Format(time.DateOnly)] += one.Cost
		all += one.Cost
		which := group{one.Name, one.Model}
		if perModel[which] == nil {
			perModel[which] = &view.ModelCost{Repository: one.Name, Model: one.Model}
		}
		sum := perModel[which]
		sum.Calls, sum.Input, sum.Output = sum.Calls+1, sum.Input+one.Input, sum.Output+one.Output
		paid[which] += one.Cost
	}
	shown := &view.Consumption{Days: []view.DayCost{}, Models: []view.ModelCost{}, Cost: dollars(all)}
	for day, cost := range perDay {
		shown.Days = append(shown.Days, view.DayCost{Day: day, Cost: dollars(cost)})
	}
	slices.SortFunc(shown.Days, func(a, b view.DayCost) int { return strings.Compare(a.Day, b.Day) })
	for which, sum := range perModel {
		sum.Cost = dollars(paid[which])
		shown.Models = append(shown.Models, *sum)
	}
	slices.SortFunc(shown.Models, func(a, b view.ModelCost) int {
		return strings.Compare(a.Repository+"\x00"+a.Model, b.Repository+"\x00"+b.Model)
	})
	return shown, nil
}

// reads of the API. Each checks the token on its way first.
func (d *Desk) reads(mux *http.ServeMux) {
	add := func(path string, answer func(r *http.Request, token store.Token) (any, error)) {
		mux.HandleFunc("GET "+path, d.withToken(func(w http.ResponseWriter, r *http.Request, token store.Token) {
			if level := rights.Level(token, r.URL.Query().Get("way")); level != rights.Read && level != rights.Write {
				reply(w, nil, missing)
				return
			}
			found, err := answer(r, token)
			reply(w, found, err)
		}))
	}
	add("/v1/status", func(r *http.Request, token store.Token) (any, error) { return d.status(r.Context(), token) })
	add("/v1/repositories", func(r *http.Request, token store.Token) (any, error) { return d.repositoriesFor(r.Context(), token) })
	add("/v1/reviews", func(r *http.Request, token store.Token) (any, error) {
		asked, err := numbers(r, map[string]limit{"pull_request": {-1, 1, math.MaxInt32}, "before": {0, 1, math.MaxInt64}, "limit": {30, 1, 100}})
		if err != nil {
			return nil, err
		}
		return d.reviews(r.Context(), token, question{r.URL.Query().Get("repository"), small(asked["pull_request"]), asked["before"], small(asked["limit"])})
	})
	add("/v1/reviews/{id}", func(r *http.Request, token store.Token) (any, error) {
		number, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			return nil, missing
		}
		return d.reviewFor(r.Context(), token, number)
	})
	add("/v1/usage", func(r *http.Request, token store.Token) (any, error) {
		asked, err := numbers(r, map[string]limit{"days": {view.CostDays, 1, 366}})
		if err != nil {
			return nil, err
		}
		return d.consumption(r.Context(), small(asked["days"]), func(repository int64) bool { return rights.MaySee(token, repository) })
	})
}

// small number, as all limits here make sure.
func small(number int64) int {
	if number < math.MinInt32 || number > math.MaxInt32 {
		return 0
	}
	return int(number)
}

type limit struct{ usual, least, most int64 }

var digits = regexp.MustCompile(`^[0-9]{1,19}$`)

// numbers from the address, within their limits.
func numbers(r *http.Request, limits map[string]limit) (map[string]int64, error) {
	found := map[string]int64{}
	for name, one := range limits {
		text := r.URL.Query().Get(name)
		if text == "" {
			found[name] = one.usual
			continue
		}
		value, err := strconv.ParseInt(text, 10, 64)
		if err != nil || !digits.MatchString(text) || value < one.least || value > one.most {
			return nil, Refusal("The value of " + name + " is not possible.")
		}
		found[name] = value
	}
	return found, nil
}

package desk

// What the web page shows. Everybody who may sign in there sees all of it.
//
// @relation(REV-040, scope=file)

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

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/life"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/model"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/money"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/publish"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/rights"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/view"
)

const perPage = 30 // jobs

// job as people see it.
func (d *Desk) job(ctx context.Context, row store.Row) (view.Job, error) {
	shown := view.Job{ID: row.ID, Repository: row.Repository, Number: row.Number, Title: row.Title, Head: row.Head, State: stateOf(row), Reason: plain(row.Reason),
		Ready: row.Ready, Created: row.Created, Batched: known(row.Batched), Deep: row.Deep, HasBegun: row.Begun, Cost: dollars(row.Cost)}
	if row.State == "waiting" {
		shown.WaitsFor = d.waitsFor(row)
	}
	if err := d.addStart(ctx, row, &shown); err != nil {
		return shown, err
	}
	if row.Progress != "" {
		var steps struct {
			Steps, Found, Dropped []string
			Done                  int
			Decided               bool
		}
		if err := json.Unmarshal([]byte(row.Progress), &steps); err != nil {
			return shown, err
		}
		shown.Steps = &view.Steps{Names: steps.Steps, Done: steps.Done, Found: len(steps.Found), Dropped: len(steps.Dropped), Decided: steps.Decided}
	}
	if row.Number != 0 {
		return shown, nil
	}
	whole, err := d.whole(ctx, row)
	shown.Whole = whole
	return shown, err
}

func (d *Desk) waitsFor(row store.Row) string {
	switch {
	case row.Reason == store.Conflict:
		return view.ForConflict
	case strings.HasPrefix(row.Reason, store.LimitMark):
		return view.ForLimit
	case !row.Batched.IsZero():
		return view.ForBatch
	case row.Attempts > 0:
		return view.ForAttempt
	case row.Reason != "":
		return view.ForReason
	case !row.Ready.After(d.now()):
		return view.ForTurn
	case row.Requested || row.Number == 0:
		return view.ForStart
	}
	return view.ForPushes
}

// addStart says whether a person can start a review at once that waits.
//
// @relation(REV-072, scope=function)
func (d *Desk) addStart(ctx context.Context, row store.Row, shown *view.Job) error {
	if _, err := d.store.Startable(ctx, row.ID); errors.Is(err, store.ErrUnknown) {
		return nil
	} else if err != nil {
		return err
	}
	about, err := d.byID(ctx, row.RepositoryID)
	if errors.Is(err, store.ErrUnknown) {
		return nil
	}
	shown.CanStart = err == nil && d.isActive(about) && about.Paused.IsZero() && shown.WaitsFor != view.ForTurn
	return err
}

func (d *Desk) whole(ctx context.Context, row store.Row) (*view.Whole, error) {
	state, err := d.store.Whole(ctx, row.ID)
	if errors.Is(err, store.ErrUnknown) {
		return &view.Whole{IsCounting: row.State == "waiting" || row.State == "running"}, nil
	} else if err != nil {
		return nil, err
	}
	parts, err := d.store.Parts(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	shown := &view.Whole{Batch: state.Batch, FinishBy: known(state.FinishBy), Ended: state.Ended, Done: state.Done, Total: state.Total}
	estimate, half, own := money.Money(0), money.Money(0), 0
	for _, one := range parts {
		estimate, half, shown.Lines = estimate+one.Estimate, half+model.InBatch(one.Estimate), shown.Lines+one.Lines
		if one.State == store.PartDone {
			own++
		}
		shown.IsOpen = shown.IsOpen || one.State == store.PartOpen || one.State == store.PartBegun
	}
	shown.Before, shown.Estimate, shown.Half = state.Done-own, dollars(estimate), dollars(half)
	return shown, nil
}

// openWhole is the review of a whole repository that is counted, offered, waits or runs, or nil.
func (d *Desk) openWhole(ctx context.Context, repository int64) (*view.Job, error) {
	last, _, err := d.store.LastWhole(ctx, repository)
	if last == 0 || err != nil {
		return nil, err
	}
	row, err := d.store.Row(ctx, last)
	if err != nil || row.State != "offered" && row.State != "waiting" && row.State != "running" {
		return nil, err
	}
	shown, err := d.job(ctx, row)
	return &shown, err
}

func (d *Desk) lines(ctx context.Context, before int64, among []int64) (view.Lines, error) {
	shown := view.Lines{Lines: []view.Line{}}
	rows, err := d.store.Ended(ctx, before, among, -1, perPage+1)
	if err != nil {
		return shown, err
	}
	if len(rows) > perPage {
		rows = rows[:perPage]
		shown.Older = rows[perPage-1].ID
	}
	ids := make([]int64, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	levels, err := d.store.Levels(ctx, ids)
	for _, row := range rows {
		shown.Lines = append(shown.Lines, view.Line{ID: row.ID, Repository: row.Repository, Number: row.Number, Title: row.Title, State: row.State, Reason: plain(row.Reason),
			Verdict: row.Verdict, Levels: levels[row.ID], Lines: row.Lines, Cost: dollars(row.Cost), At: row.At})
	}
	return shown, err
}

func entries(unknown []config.Unknown) []view.Entry {
	shown := make([]view.Entry, len(unknown))
	for i, one := range unknown {
		shown[i] = view.Entry(one)
	}
	return shown
}

// lacking finds the right that the GitHub App does not have in an error of internal/github.
var lacking = regexp.MustCompile(`the GitHub App has no permission "(.{1,100}?)" in `)

// needs of a person, the most urgent kind first, found only in what the service has stored. Nobody is asked, and nothing is
// guessed. Only active repositories count.
//
// @relation(REV-950, scope=function)
func (d *Desk) needs(ctx context.Context, all []store.Known) ([]view.Need, error) {
	active := map[string]store.Known{}
	for _, one := range all {
		if d.isActive(one) {
			active[one.Name] = one
		}
	}
	rows, err := d.store.Currents(ctx, d.now().AddDate(0, 0, -view.NeedDays))
	if err != nil {
		return nil, err
	}
	rows = slices.DeleteFunc(rows, func(row store.Current) bool { _, is := active[row.Repository]; return !is })
	found, err := d.blocking(ctx, rows)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.State == "failed" {
			about := active[row.Repository]
			found = append(found, view.Need{Kind: view.Failed, Repository: row.Repository, Number: row.Number, Job: row.Job, Title: row.Title, Reason: plain(row.Reason),
				CanOrder: row.Number != 0 && d.publishes(about) && about.Paused.IsZero()})
		}
	}
	unwritten, missing := rightsThatAreMissing(rows)
	found = append(found, unwritten...)
	var files, unknown []view.Need
	for _, one := range all {
		if !d.isActive(one) {
			continue
		}
		setup, err := d.store.Setup(ctx, one.ID)
		if err != nil {
			return nil, err
		}
		if d.isNotInstalled(one) {
			found = append(found, view.Need{Kind: view.NotInstalled, Repository: one.Name})
		} else if setup != nil && !setup.Exists {
			if right := lacking.FindStringSubmatch(setup.Refused); right != nil {
				missing = addRight(missing, one.Name, right[1], 0)
			}
		}
		if setup != nil && setup.Overruled != "" {
			files = append(files, view.Need{Kind: view.TwoFiles, Repository: one.Name, File: setup.File, Overruled: setup.Overruled})
		}
		if setup != nil && len(setup.Unknown) > 0 {
			unknown = append(unknown, view.Need{Kind: view.Unknown, Repository: one.Name, Unknown: entries(setup.Unknown)})
		}
	}
	found = slices.Concat(found, missing, files, unknown)
	if len(d.settings.Unknown) > 0 {
		found = append(found, view.Need{Kind: view.UnknownOwn, Unknown: entries(d.settings.Unknown)})
	}
	return found, nil
}

// blocking findings of pull requests. A review that is under way looks at them again.
func (d *Desk) blocking(ctx context.Context, rows []store.Current) ([]view.Need, error) {
	chosen, reviews := []store.Current{}, []int64{}
	for _, row := range rows {
		if row.Number != 0 && row.Verdict == "open" && row.State != "waiting" && row.State != "running" && (row.State != "skipped" || row.Reason != store.Closed) &&
			(row.Written == "" || row.Written == publish.Recommended) {
			chosen, reviews = append(chosen, row), append(reviews, row.Review)
		}
	}
	levels, err := d.store.Levels(ctx, reviews)
	found := []view.Need{}
	for _, row := range chosen {
		need := view.Need{Kind: view.Blocking, Repository: row.Repository, Number: row.Number, Job: row.Review, Title: row.Title, Levels: map[string]int{}}
		for _, level := range publish.Severities {
			if count := levels[row.Review][level]; count > 0 {
				need.Levels[level] = count
			}
		}
		if row.Written != "" {
			need.Pending = &row.Pending
		}
		found = append(found, need)
	}
	return found, err
}

func addRight(missing []view.Need, repository, right string, job int64) []view.Need {
	if slices.ContainsFunc(missing, func(one view.Need) bool { return one.Repository == repository && one.Reason == right }) {
		return missing
	}
	return append(missing, view.Need{Kind: view.Permission, Repository: repository, Job: job, Reason: right})
}

// rightsThatAreMissing in reviews that could not be written. A newer one that stands on the platform shows that the right is
// there now. Pull requests and issues need different ones.
func rightsThatAreMissing(rows []store.Current) (unwritten, missing []view.Need) {
	type kind struct {
		repository string
		isPull     bool
	}
	written := map[kind]int64{}
	for _, row := range rows {
		if row.Post == "done" {
			which := kind{row.Repository, row.Number != 0}
			written[which] = max(written[which], row.Review)
		}
	}
	for _, row := range rows {
		if right := lacking.FindStringSubmatch(row.PostReason); right != nil && row.Review > written[kind{row.Repository, row.Number != 0}] {
			missing = addRight(missing, row.Repository, right[1], 0)
		}
		if row.Post == "failed" { // also then, because the right alone does not write it
			unwritten = append(unwritten, view.Need{Kind: view.Unwritten, Repository: row.Repository, Number: row.Number, Job: row.Review, Title: row.Title, Reason: row.PostReason})
		}
		if right := lacking.FindStringSubmatch(row.Refused); right != nil {
			missing = addRight(missing, row.Repository, right[1], row.Review)
		}
	}
	return unwritten, missing
}

// searched is when the last search for repositories worked, why the newest one did not, and which accounts were left out.
func (d *Desk) searched() (at time.Time, failed string, others []string) {
	d.found.mutex.Lock()
	defer d.found.mutex.Unlock()
	if d.found.failed != nil {
		failed = d.found.failed.Error()
	}
	return d.found.at, failed, append([]string{}, d.found.others...)
}

// isNotInstalled is only known after a search.
func (d *Desk) isNotInstalled(one store.Known) bool {
	at, _, _ := d.searched()
	return !at.IsZero() && !one.Access
}

// page has what every page needs.
type page struct {
	menu  view.Menu
	needs []view.Need
	all   []store.Known
	total map[int64]store.Total
}

func (d *Desk) page(ctx context.Context) (*page, error) {
	all, totals, err := d.reachable(ctx)
	if err != nil {
		return nil, err
	}
	needs, err := d.needs(ctx, all)
	found := &page{needs: needs, all: all, total: totals, menu: view.Menu{Needs: len(needs)}}
	for _, one := range all {
		if d.isActive(one) {
			found.menu.Active++
		}
	}
	return found, err
}

func (d *Desk) repository(ctx context.Context, about store.Known, total store.Total) (view.Repository, error) {
	setup, err := d.store.Setup(ctx, about.ID)
	return view.Repository{Name: about.Name, IsActive: d.isActive(about), IsFixed: d.repositories.IsFixed(about.Name), IsMissing: d.isActive(about) && d.isNotInstalled(about), IsUnknown: about.ID == 0,
		Publishes: d.publishes(about), Paused: known(about.Paused), HasUnknown: setup != nil && len(setup.Unknown) > 0, Reviews: total.Reviews, Pulls: total.Pulls,
		Recent: dollars(total.Recent), Cost: dollars(total.Cost)}, err
}

func (d *Desk) overview(ctx context.Context, before int64) (*view.Overview, error) {
	about, err := d.page(ctx)
	if err != nil {
		return nil, err
	}
	shown := &view.Overview{Menu: about.menu, Needs: about.needs, Paused: []string{}, Running: []view.Job{}, Waiting: []view.Job{}}
	if shown.Reviews, err = d.lines(ctx, before, nil); before > 0 || err != nil {
		return shown, err
	}
	for _, one := range about.all {
		if d.isActive(one) && !one.Paused.IsZero() {
			shown.Paused = append(shown.Paused, one.Name)
		}
	}
	last, alive, err := life.IsAlive(ctx, d.store, d.settings.PollSeconds, d.now())
	if err != nil {
		return nil, err
	}
	shown.LastActive, shown.IsAlive = known(last), alive
	if shown.Limits, err = d.limits(ctx); err != nil {
		return nil, err
	}
	queue, err := d.store.Queue(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range queue {
		job, err := d.job(ctx, row)
		if err != nil {
			return nil, err
		}
		// A whole repository only waits between two parts if there is a reason, such as a pause or a limit.
		if row.State == "running" || row.Number == 0 && row.Model != "" && row.Reason == "" && job.Whole.Done > job.Whole.Before {
			shown.Running = append(shown.Running, job)
		} else {
			shown.Waiting = append(shown.Waiting, job)
		}
	}
	return shown, nil
}

func (d *Desk) allRepositories(ctx context.Context) (*view.Repositories, error) {
	about, err := d.page(ctx)
	if err != nil {
		return nil, err
	}
	at, failed, others := d.searched()
	shown := &view.Repositories{Menu: about.menu, Searched: known(at), Error: failed, Others: others, Active: []view.Repository{}, Offered: []view.Repository{}}
	for _, one := range about.all {
		row, err := d.repository(ctx, one, about.total[one.ID])
		if err != nil {
			return nil, err
		}
		if row.IsActive {
			shown.Active = append(shown.Active, row)
		} else if one.Access {
			shown.Offered = append(shown.Offered, row)
		}
	}
	return shown, nil
}

func (d *Desk) oneRepository(ctx context.Context, name string, before int64) (*view.RepositoryPage, error) {
	about, err := d.page(ctx)
	if err != nil {
		return nil, err
	}
	place := slices.IndexFunc(about.all, func(one store.Known) bool { return strings.EqualFold(one.Name, name) })
	if place < 0 {
		return nil, missing
	}
	one := about.all[place]
	shown := &view.RepositoryPage{Menu: about.menu, Branch: one.Branch, Commands: []view.Command{}}
	if shown.Repository, err = d.repository(ctx, one, about.total[one.ID]); err != nil {
		return nil, err
	}
	if shown.Reviews, err = d.lines(ctx, before, []int64{one.ID}); before > 0 || err != nil {
		return shown, err
	}
	setup, err := d.store.Setup(ctx, one.ID)
	if err != nil {
		return nil, err
	}
	if setup != nil {
		shown.Setup = &view.Setup{Exists: setup.Exists, File: setup.File, Overruled: setup.Overruled, Unknown: entries(setup.Unknown), Pull: setup.Pull, Refused: setup.Refused}
	}
	if shown.Commands, err = d.commands(ctx, one.ID); err != nil {
		return nil, err
	}
	if shown.Limits, err = d.limits(ctx); err != nil {
		return nil, err
	}
	return shown, d.addWhole(ctx, one.ID, shown)
}

// addWhole says what is known of reviews of the whole repository.
//
// @relation(REV-052, REV-103, scope=function)
func (d *Desk) addWhole(ctx context.Context, repository int64, shown *view.RepositoryPage) (err error) {
	if shown.Open, err = d.openWhole(ctx, repository); shown.Open != nil || err != nil {
		return err
	}
	last, rest, err := d.store.LastWhole(ctx, repository)
	if last == 0 || err != nil {
		return err
	}
	row, err := d.store.Row(ctx, last)
	if err != nil {
		return err
	}
	job, err := d.job(ctx, row)
	if err != nil {
		return err
	}
	shown.Last = &job
	if rest == 0 {
		return nil
	}
	before, err := d.store.Row(ctx, rest)
	if err != nil {
		return err
	}
	state, err := d.store.Whole(ctx, rest)
	if err == nil {
		shown.Rest = &view.Rest{Done: state.Done, Total: state.Total, Head: before.Head}
	}
	return err
}

// commands with what they have cost, the dearest first.
//
// @relation(REV-048, scope=function)
func (d *Desk) commands(ctx context.Context, repository int64) ([]view.Command, error) {
	runs, err := d.store.Runs(ctx, repository)
	if err != nil {
		return nil, err
	}
	type key struct{ command, author string }
	type sum struct {
		runs   map[int64]bool
		models map[string]*view.ModelCost
		cost   money.Money
		paid   map[string]money.Money
	}
	groups, order := map[key]*sum{}, []key{}
	for _, run := range runs {
		which := key{run.Command, run.Author}
		if groups[which] == nil {
			groups[which], order = &sum{map[int64]bool{}, map[string]*view.ModelCost{}, 0, map[string]money.Money{}}, append(order, which)
		}
		group := groups[which]
		group.runs[run.ID] = true
		if run.Model == "" {
			continue
		}
		if group.models[run.Model] == nil {
			group.models[run.Model] = &view.ModelCost{Model: run.Model}
		}
		group.models[run.Model].Calls++
		group.cost, group.paid[run.Model] = group.cost+run.Cost, group.paid[run.Model]+run.Cost
	}
	slices.SortFunc(order, func(a, b key) int {
		if more := groups[b].cost - groups[a].cost; more != 0 {
			return map[bool]int{true: 1, false: -1}[more > 0]
		}
		return strings.Compare(a.command+"\x00"+a.author, b.command+"\x00"+b.author)
	})
	shown := []view.Command{}
	for _, which := range order {
		group := groups[which]
		one := view.Command{Command: which.command, Author: which.author, Times: len(group.runs), Cost: dollars(group.cost), Models: []view.ModelCost{}}
		for name, used := range group.models {
			used.Cost = dollars(group.paid[name])
			one.Models = append(one.Models, *used)
		}
		slices.SortFunc(one.Models, func(a, b view.ModelCost) int {
			if a.Cost != b.Cost {
				return map[bool]int{true: 1, false: -1}[b.Cost > a.Cost]
			}
			return strings.Compare(a.Model, b.Model)
		})
		shown = append(shown, one)
	}
	return shown, nil
}

func (d *Desk) oneJob(ctx context.Context, number int64) (*view.JobPage, error) {
	row, err := d.store.Row(ctx, number)
	if errors.Is(err, store.ErrUnknown) || err == nil && row.State == "before" {
		return nil, missing
	} else if err != nil {
		return nil, err
	}
	about, err := d.page(ctx)
	if err != nil {
		return nil, err
	}
	shown := &view.JobPage{Menu: about.menu, Lines: row.Lines, Model: row.Model, At: row.At}
	if shown.Job, err = d.job(ctx, row); err != nil {
		return nil, err
	}
	data, guide, err := d.store.ReviewData(ctx, number)
	if errors.Is(err, store.ErrUnknown) {
		return shown, nil
	} else if err != nil {
		return nil, err
	}
	shown.HasReview, shown.Data = true, data
	if guide != "" {
		shown.Guide = json.RawMessage(guide)
	}
	if row.Number != 0 || row.Post == "" {
		return shown, nil
	}
	results, err := d.store.WholeResults(ctx, number)
	if err != nil || len(results) == 0 {
		return shown, err
	}
	shown.OnPlatform = &view.OnPlatform{State: row.Post, Reason: row.PostReason, Drafts: []string{}, Refused: results[len(results)-1].Refused}
	for _, one := range results {
		if one.Issue != 0 {
			shown.OnPlatform.Issue = one.Issue
		}
		if strings.HasPrefix(one.Advisory, "https://") {
			shown.OnPlatform.Drafts = append(shown.OnPlatform.Drafts, one.Advisory)
		}
	}
	return shown, nil
}

func (d *Desk) cost(ctx context.Context) (*view.Cost, error) {
	about, err := d.page(ctx)
	if err != nil {
		return nil, err
	}
	used, err := d.consumption(ctx, view.CostDays, func(int64) bool { return true })
	if err != nil {
		return nil, err
	}
	perDay := map[string]float64{}
	for _, one := range used.Days {
		perDay[one.Day] = one.Cost
	}
	shown := &view.Cost{Menu: about.menu, Models: used.Models}
	for day := d.firstDay(view.CostDays); len(shown.Days) < view.CostDays; day = day.AddDate(0, 0, 1) {
		name := day.Format(time.DateOnly)
		shown.Days = append(shown.Days, view.DayCost{Day: name, Cost: perDay[name]})
	}
	windows, err := d.limits(ctx)
	for _, one := range windows {
		if one.Name == "month" {
			shown.Month = one
		}
	}
	return shown, err
}

// tokensOf a person, and what can be chosen for a new one.
//
// @relation(REV-098, scope=function)
func (d *Desk) tokensOf(ctx context.Context, who rights.Creator) (*view.Tokens, error) {
	about, err := d.page(ctx)
	if err != nil {
		return nil, err
	}
	shown := &view.Tokens{Menu: about.menu, Tokens: []view.Token{}, Repositories: []string{}}
	names := map[int64]string{}
	for _, one := range about.all {
		names[one.ID] = one.Name
		if d.isActive(one) && one.ID != 0 { // a token belongs to the number, which is not known yet
			shown.Repositories = append(shown.Repositories, one.Name)
		}
	}
	all, err := d.tokens.Of(ctx, who)
	for _, token := range all {
		spent, failed := d.spent(ctx, token)
		err = errors.Join(err, failed)
		one := view.Token{ID: token.ID, Name: token.Name, API: token.API, MCP: token.MCP, Security: token.Security, Everywhere: token.Everywhere, Budget: dollars(token.Budget),
			Spent: math.Round(dollars(spent)*100) / 100, Created: token.Created, Until: token.Until, Holds: d.now().Before(token.Until), Repositories: []string{}}
		for _, id := range token.Repositories {
			if name := names[id]; name != "" {
				one.Repositories = append(one.Repositories, name)
			}
		}
		shown.Tokens = append(shown.Tokens, one)
	}
	return shown, err
}

// pages of the web page.
func (d *Desk) pages(mux *http.ServeMux) {
	add := func(path string, answer func(r *http.Request, before int64) (any, error)) {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			asked, err := numbers(r, map[string]limit{"before": {0, 1, math.MaxInt64}})
			var found any
			if err == nil {
				found, err = answer(r, asked["before"])
			}
			reply(w, found, err)
		})
	}
	add("/v1/pages/overview", func(r *http.Request, before int64) (any, error) { return d.overview(r.Context(), before) })
	add("/v1/pages/repositories", func(r *http.Request, _ int64) (any, error) { return d.allRepositories(r.Context()) })
	add("/v1/pages/repositories/{owner}/{name}", func(r *http.Request, before int64) (any, error) {
		return d.oneRepository(r.Context(), r.PathValue("owner")+"/"+r.PathValue("name"), before)
	})
	add("/v1/pages/jobs/{id}", func(r *http.Request, _ int64) (any, error) {
		number, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			return nil, missing
		}
		return d.oneJob(r.Context(), number)
	})
	add("/v1/pages/cost", func(r *http.Request, _ int64) (any, error) { return d.cost(r.Context()) })
	add("/v1/pages/menu", func(r *http.Request, _ int64) (any, error) {
		about, err := d.page(r.Context())
		if err != nil {
			return nil, err
		}
		return about.menu, nil
	})
	add("/v1/state", func(*http.Request, int64) (any, error) { return map[string]string{"state": d.store.State()}, nil })
}

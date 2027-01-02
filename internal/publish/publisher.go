package publish

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/command"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/github"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/rights"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/run"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/texts"
)

// Until the next attempt to write a result after a failure.
var retries = []time.Duration{5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour}

// checksPause is how long to wait after the platform has refused an entry among the checks, usually for a missing right.
const checksPause = time.Hour

// Platform is what the publisher needs of one.
type Platform interface {
	Number(ctx context.Context, name string) (int64, error)
	OwnName(ctx context.Context) (string, error)
	Comments(ctx context.Context, name string, number int) ([]platform.Post, error)
	Reviews(ctx context.Context, name string, number int) ([]platform.Post, error)
	Remarks(ctx context.Context, name string, number int) ([]platform.Placed, error)
	Conversations(ctx context.Context, name string, number int) (map[int64]platform.Conversation, error)
	CloseConversation(ctx context.Context, name, conversation string) error
	VisibleLines(ctx context.Context, name, base, head string) (map[string][]int, error)
	WriteComment(ctx context.Context, name string, number int, text string, replaces int64) error
	RewriteRemark(ctx context.Context, name string, remark int64, text string) error
	RewriteReview(ctx context.Context, name string, number int, review int64, text string) error
	WriteFileRemark(ctx context.Context, name string, number int, commit string, remark platform.Remark) error
	WriteReview(ctx context.Context, name string, number int, commit, text string, remarks []platform.Remark) error
	WriteIssue(ctx context.Context, name, title, text, mark string, number int) (int, error)
	WriteAdvisory(ctx context.Context, name, title, text, mark, severity string) (string, error)
	ShowCheck(ctx context.Context, name, head string, job, run int64, address string, check platform.Check) (int64, error)
}

// Settings that the texts of a review need. They are those of its target branch when it was done.
type Settings struct {
	Language  string           `json:"language"`
	Overruled string           `json:"overruled"` // a second settings file, which has no effect
	Unknown   []config.Unknown `json:"unknown"`
}

// Publisher works for one goroutine.
type Publisher struct {
	Settings     config.Settings
	Platform     Platform
	Store        *store.Store
	Repositories rights.Repositories
	Now          func() time.Time
	// Language of a repository now.
	Language func(ctx context.Context, name string) string

	noChecks map[int64]time.Time // repositories where the platform refuses entries, and until when
}

// WhyNot gives the state and the reason of a result that is not written, both empty if it is.
func WhyNot(publishes, hasNewer bool) (state, reason string) {
	switch {
	case !publishes:
		return "skipped", "the service does not write into this repository"
	case hasNewer:
		return "superseded", "a newer review replaced it"
	}
	return "", ""
}

// Next writes one result. Gives false if none is ready. A failure does not touch the review, which stays in the database.
//
// @relation(REV-005, REV-006, REV-007, scope=function)
func (p *Publisher) Next(ctx context.Context) (bool, error) {
	post, err := p.Store.NextPost(ctx, p.Settings.URL, p.Now())
	if post == nil || err != nil {
		return false, err
	}
	log := slog.With("job", post.Job, "repository", post.Repository, "number", post.Number)
	publishes, err := p.Repositories.Publishes(ctx, post.Repository)
	if err != nil {
		return false, err
	}
	if state, reason := WhyNot(publishes, post.Newer); state != "" {
		return true, p.Store.EndPost(ctx, post.Job, state, reason)
	}
	var posted *store.Posted
	err = run.Safely("publisher", func() (err error) { // the other results go on, whatever one of them does
		posted, err = p.write(ctx, post)
		return err
	}, "job", post.Job)
	if err == nil {
		log.Info("the review is written")
		return true, p.Store.FinishPost(ctx, post.Job, *posted)
	}
	if ctx.Err() != nil {
		return true, ctx.Err()
	}
	log.Error("the review is not written", "error", err)
	if post.Attempts >= len(retries) {
		return true, p.Store.EndPost(ctx, post.Job, "failed", err.Error())
	}
	return true, p.Store.PostponePost(ctx, post.Job, p.Now().Add(retries[post.Attempts]), err.Error())
}

// writing is the work on one pull request.
type writing struct {
	*Publisher
	post     *store.Post
	t        texts.Texts
	review   Review
	settings Settings
	own      string
	earlier  []EarlierFix
	talks    map[int64]platform.Conversation
	log      *slog.Logger
}

// write a review. After an interruption, what already stands in the pull request is not written again.
func (p *Publisher) write(ctx context.Context, post *store.Post) (*store.Posted, error) {
	w := &writing{Publisher: p, post: post, log: slog.With("job", post.Job, "repository", post.Repository, "number", post.Number)}
	if err := errors.Join(json.Unmarshal(post.Data, &w.review), json.Unmarshal(post.Settings, &w.settings)); err != nil {
		return nil, fmt.Errorf("the review is not readable: %w", err)
	}
	if w.settings.Language == "" { // taken over from an earlier version, which has not kept it
		w.settings.Language = p.Language(ctx, post.Repository)
	}
	number, err := p.Platform.Number(ctx, post.Repository)
	if err != nil {
		return nil, err
	}
	if number != post.Platform { // the findings must not reach somebody who has taken over the name
		return nil, errors.New("the platform has another repository under this name")
	}
	translated, err := w.Store.Texts(ctx, w.settings.Language)
	if err != nil {
		return nil, err
	}
	w.t = texts.New(w.settings.Language, translated)
	if post.Number == 0 {
		return &store.Posted{State: "done"}, w.writeWhole(ctx)
	}
	if err := w.prepare(ctx); err != nil {
		return nil, err
	}
	described, err := w.described(ctx)
	if err != nil {
		return nil, err
	}
	found, standing, err := w.look(ctx)
	if err != nil {
		return nil, err
	}
	if err := w.writeGuide(ctx, guide(&w.review, described, w.t, found, w.settings.Overruled, w.settings.Unknown)); err != nil {
		return nil, err
	}
	isNews := slices.ContainsFunc(w.review.Findings, func(one Finding) bool { return !one.stands(post.Standing) })
	if isNews && !slices.ContainsFunc(standing, func(one platform.Post) bool { return strings.HasPrefix(one.Text, w.reviewMark()) }) {
		if err := w.writeReview(ctx, found); err != nil {
			return nil, err
		}
		if found, standing, err = w.look(ctx); err != nil {
			return nil, err
		}
	}
	if err := w.markFixed(ctx, found); err != nil {
		return nil, err
	}
	if err := w.refresh(ctx, standing, overview(&w.review, found, w.address(), w.t, nil)); err != nil {
		return nil, err
	}
	posted := &store.Posted{State: "done", Conversations: map[int64]bool{}}
	posted.Verdict, posted.Pending = result(found)
	for _, one := range found { // what is fixed looks the same in the list, whatever happens to its conversation
		if talk, _ := w.talk(one); one.remark != nil && one.state != isFixed { // a new one is not closed
			posted.Conversations[one.remark.ID] = talk.Closed
		}
	}
	return posted, nil
}

func (w *writing) talk(one Entry) (talk platform.Conversation, known bool) {
	if one.remark != nil {
		talk, known = w.talks[one.remark.ID]
	}
	return talk, known
}

func (w *writing) address() string {
	return fmt.Sprintf("%s/%s/pull/%d", w.Settings.URL, w.post.Repository, w.post.Number)
}

func (w *writing) reviewMark() string { return fmt.Sprintf("%s%d -->", reviewMark, w.post.Job) }

func (w *writing) prepare(ctx context.Context) (err error) {
	if w.own, err = w.Platform.OwnName(ctx); err != nil {
		return err
	}
	fixes, err := w.Store.EarlierFixes(ctx, w.post)
	if err != nil {
		return err
	}
	for _, one := range fixes {
		fix := EarlierFix{Commit: one.Head}
		if err := json.Unmarshal(one.Data, &fix.Fixed); err != nil {
			return fmt.Errorf("an earlier review is not readable: %w", err)
		}
		w.earlier = append(w.earlier, fix)
	}
	if w.talks, err = w.Platform.Conversations(ctx, w.post.Repository, w.post.Number); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		w.log.Warn("it is not known which conversations are closed", "error", err)
		w.talks = nil
	}
	return nil
}

// described gives the guide of the model, or nil if it gave no answer. Without the model, the last description still fits the
// code.
func (w *writing) described(ctx context.Context) (*Described, error) {
	text, earlier := w.post.Guide, false
	if text == "" && w.review.Usage.Calls == 0 {
		var err error
		if text, err = w.Store.EarlierGuide(ctx, w.post); err != nil {
			return nil, err
		}
		earlier = true
	}
	var found *Described
	if text != "" {
		if err := json.Unmarshal([]byte(text), &found); err != nil {
			return nil, fmt.Errorf("the guide is not readable: %w", err)
		}
	}
	if earlier {
		if found == nil {
			found = &Described{Summary: w.t.Say("Only generated files or data are new. So only the packages were compared, without the model.")}
		}
		found.Model, found.Dollars, found.Usage = w.review.Model, 0, Usage{}
	}
	return found, nil
}

// look at what stands in the pull request now.
func (w *writing) look(ctx context.Context) (found []Entry, standing []platform.Post, err error) {
	placed, err := w.Platform.Remarks(ctx, w.post.Repository, w.post.Number)
	if err != nil {
		return nil, nil, err
	}
	placed = slices.DeleteFunc(placed, func(one platform.Placed) bool { return one.Author != w.own })
	standing, err = w.Platform.Reviews(ctx, w.post.Repository, w.post.Number)
	standing = slices.DeleteFunc(standing, func(one platform.Post) bool { return one.Author != w.own || !strings.HasPrefix(one.Text, reviewMark) })
	return entries(&w.review, w.post.Job, w.earlier, placed, w.talks, w.post.Standing), standing, err
}

func (w *writing) writeGuide(ctx context.Context, text string) error {
	comments, err := w.Platform.Comments(ctx, w.post.Repository, w.post.Number)
	if err != nil {
		return err
	}
	replaces := int64(0)
	for _, one := range comments {
		if one.Author == w.own && strings.HasPrefix(one.Text, guideMark) {
			replaces = one.ID
			break
		}
	}
	return w.Platform.WriteComment(ctx, w.post.Repository, w.post.Number, text, replaces)
}

// isRefused says whether the platform does not take this content, or does not know the commit.
func isRefused(err error) bool {
	status := github.StatusOf(err)
	return status == http.StatusNotFound || status == http.StatusUnprocessableEntity
}

func isForbidden(err error) bool { return github.StatusOf(err) == http.StatusForbidden }

func (w *writing) writeReview(ctx context.Context, found []Entry) error {
	err := w.writeOnLines(ctx, found)
	if !isRefused(err) {
		return err
	}
	// The platform does not know or refuses a commit that a forced push has removed. Then everything goes into the text.
	w.log.Warn("the remarks go into the text", "error", err)
	text := overview(&w.review, found, w.address(), w.t, nil)
	return w.Platform.WriteReview(ctx, w.post.Repository, w.post.Number, "", w.reviewMark()+"\n"+text, nil)
}

func (w *writing) writeOnLines(ctx context.Context, found []Entry) error {
	visible, err := w.Platform.VisibleLines(ctx, w.post.Repository, w.post.Target, w.post.Head)
	if err != nil {
		return err
	}
	onFiles := fileRemarks(&w.review, w.post.Job, visible, found, w.post.Standing, w.Settings.URL+"/"+w.post.Repository, w.t)
	for _, one := range onFiles {
		// What the platform refuses goes into the text of the review.
		if err := w.Platform.WriteFileRemark(ctx, w.post.Repository, w.post.Number, w.post.Head, one); isRefused(err) {
			w.log.Warn("no comment on a file", "path", one.Path, "error", err)
		} else if err != nil {
			return err
		}
	}
	if len(onFiles) > 0 { // with their addresses
		if found, _, err = w.look(ctx); err != nil {
			return err
		}
	}
	remarks := newRemarks(&w.review, w.post.Job, visible, found, w.post.Standing, w.t)
	text := overview(&w.review, found, w.address(), w.t, remarks)
	return w.Platform.WriteReview(ctx, w.post.Repository, w.post.Number, w.post.Head, w.reviewMark()+"\n"+text, remarks)
}

// markFixed also makes up for what an earlier attempt could not do. What a person has opened again stays open. Without the
// right to close conversations, the note in the comment has to do.
//
// @relation(REV-005, REV-041, REV-118, scope=function)
func (w *writing) markFixed(ctx context.Context, found []Entry) error {
	mayClose := true
	for _, one := range found {
		if one.state != isFixed || one.remark == nil {
			continue
		}
		noted := strings.HasPrefix(one.remark.Text, fixedMark)
		if noted && strings.Contains(one.remark.Text, closedMark) {
			continue
		}
		talk, known := w.talk(one)
		closed := talk.Closed
		if !noted { // first, or a failure below would leave a closed conversation without a reason
			if err := w.Platform.RewriteRemark(ctx, w.post.Repository, one.remark.ID, remarkText(one, w.t, closed)); err != nil {
				return err
			}
		}
		if known && !closed && mayClose {
			switch err := w.Platform.CloseConversation(ctx, w.post.Repository, talk.ID); {
			case isForbidden(err):
				w.log.Warn("conversations stay open", "error", err)
				mayClose = false
			case err != nil:
				return err
			default:
				noted, closed = true, true
			}
		}
		if noted && closed {
			if err := w.Platform.RewriteRemark(ctx, w.post.Repository, one.remark.ID, remarkText(one, w.t, true)); err != nil {
				return err
			}
		}
	}
	return nil
}

// refresh the newest review, which shows the state of now, also if this job found nothing new. The others point to it.
func (w *writing) refresh(ctx context.Context, standing []platform.Post, text string) error {
	if len(standing) == 0 {
		return nil
	}
	newest := slices.MaxFunc(standing, func(a, b platform.Post) int { return cmp.Compare(a.ID, b.ID) })
	pointer := replaced(fmt.Sprintf("%s#pullrequestreview-%d", w.address(), newest.ID), w.t)
	for _, one := range standing {
		now := strings.ReplaceAll(one.Text, "\r\n", "\n")
		mark, _, _ := strings.Cut(now, "\n")
		wanted := mark + "\n" + pointer
		if one.ID == newest.ID {
			wanted = mark + "\n" + text
		}
		if strings.TrimSpace(now) == strings.TrimSpace(wanted) {
			continue
		}
		err := w.Platform.RewriteReview(ctx, w.post.Repository, w.post.Number, one.ID, wanted)
		if isForbidden(err) || isRefused(err) {
			w.log.Warn("the list of findings is not up to date", "error", err)
		} else if err != nil {
			return err
		}
	}
	return nil
}

// entry among the checks, as the database keeps it.
type entry struct {
	platform.Check
	Language string `json:"language"`
}

// ShowChecks brings the entries among the checks of the commits up to date with the queue. Only here, and not at every change of
// a job. So an entry is right again after any interruption. onlyFinish: no new ones appear, and those that are there are finished, because
// the repository is not active any more, or the service only shows its results on the web page.
//
// @relation(REV-044, scope=function)
func (p *Publisher) ShowChecks(ctx context.Context, name string, id int64, onlyFinish bool) error {
	if p.Now().Before(p.noChecks[id]) {
		return nil
	}
	jobs, err := p.Store.ToShow(ctx, id)
	if err != nil || len(jobs) == 0 {
		return err
	}
	_, isPaused, err := p.Repositories.PausedSince(ctx, name)
	if err != nil {
		return err
	}
	own, err := p.Platform.OwnName(ctx)
	if err != nil {
		return err
	}
	for _, job := range jobs {
		if onlyFinish && job.Run == 0 {
			continue // nothing new appears there
		}
		before := entry{Language: "English"}
		if job.Shown != "" {
			if err := json.Unmarshal([]byte(job.Shown), &before); err != nil {
				return err
			}
		}
		language := before.Language // what is finished keeps it, or a new setting would write all old entries again
		if before.Status != "completed" {
			language = p.Language(ctx, name)
		}
		translated, err := p.Store.Texts(ctx, language)
		if err != nil {
			return err
		}
		may := !isPaused && p.canStart(job) // both the command and the button only where they start the review
		order, address := "", fmt.Sprintf("%s/%s/pull/%d", p.Settings.URL, name, job.Number)
		if may {
			order = "@" + strings.TrimSuffix(own, "[bot]") + " " + command.Command{Name: "review", Deep: job.Deep}.String()
			if p.Settings.WebAddress != "" {
				address = fmt.Sprintf("%s/jobs/%d", p.Settings.WebAddress, job.Job)
			}
		}
		wanted := check(job, texts.New(language, translated), p.Now(), order)
		if wanted == nil || job.Shown != "" && before == (entry{*wanted, language}) {
			continue
		}
		stop, err := p.show(ctx, name, id, job, address, entry{*wanted, language})
		if err == nil && stop && onlyFinish {
			return p.Store.GiveUpChecks(ctx, id)
		}
		if stop || err != nil {
			return err
		}
	}
	return nil
}

// show one entry. stop: the platform takes none from this service.
func (p *Publisher) show(ctx context.Context, name string, id int64, job store.Shown, address string, wanted entry) (stop bool, err error) {
	run, err := p.Platform.ShowCheck(ctx, name, job.Head, job.Job, job.Run, address, wanted.Check)
	if isForbidden(err) {
		slog.Warn("no entries among the checks", "repository", name, "error", err)
		if p.noChecks == nil {
			p.noChecks = map[int64]time.Time{}
		}
		p.noChecks[id] = p.Now().Add(checksPause)
		return true, nil
	}
	if isRefused(err) {
		slog.Warn("no entry among the checks", "repository", name, "number", job.Number, "error", err)
		run = 0 // the commit is gone, for example after a forced push
	} else if err != nil {
		return true, err // the next look tries again
	}
	text, err := json.Marshal(wanted)
	if err != nil {
		return true, err
	}
	return false, p.Store.KeepShown(ctx, job.Job, run, string(text))
}

// canStart says whether a person can start a review at once that waits.
//
// @relation(REV-072, scope=function)
func (p *Publisher) canStart(job store.Shown) bool {
	return !job.Requested && (job.State == "batch" || job.State == "waiting" && (job.Reason == store.Conflict ||
		job.Ready.After(p.Now()) && !strings.HasPrefix(job.Reason, store.LimitMark)))
}

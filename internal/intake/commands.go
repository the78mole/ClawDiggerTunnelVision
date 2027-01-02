package intake

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/command"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/github"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/texts"
)

const botEnding = "[bot]"

// listen carries out the commands in new comments. What was written before the first look does not count.
//
// @relation(REV-009, scope=function)
func (i *Intake) listen(ctx context.Context, name string, id int64) error {
	since, err := i.store.CommentsUntil(ctx, id)
	if err != nil {
		return err
	}
	if since == "" {
		return i.store.SetCommentsUntil(ctx, id, i.now().UTC().Format(time.RFC3339))
	}
	own, err := i.platform.OwnName(ctx)
	if err != nil {
		return err
	}
	comments, err := i.platform.Spoken(ctx, name, since)
	if err != nil {
		return err
	}
	slug := strings.TrimSuffix(own, botEnding)
	for _, comment := range comments {
		if err := i.hear(ctx, name, id, comment, own, slug); err != nil {
			return err
		}
		since = max(since, comment.Updated)
	}
	return i.store.SetCommentsUntil(ctx, id, since)
}

func (i *Intake) hear(ctx context.Context, name string, id int64, comment platform.Spoken, own, slug string) error {
	// What was changed later does not count either, or an old comment could start something.
	if comment.Number == 0 || comment.Created != comment.Updated || comment.Author == own {
		return nil
	}
	given := command.Parse(comment.Text, slug)
	if given == nil {
		return nil
	}
	if done, err := i.store.CommandDone(ctx, id, comment.ID); done || err != nil {
		return err
	}
	if err := i.verify(ctx, name, id); err != nil {
		return err
	}
	answer, done, err := i.obey(ctx, name, id, comment, *given, slug)
	if err != nil {
		return err
	}
	words, author := "", ""
	if done {
		words, author = given.String(), comment.Author
	}
	return i.store.FinishCommand(ctx, id, comment.ID, comment.Number, words, author, answer, i.now())
}

// obey gives the answer, and whether the command was carried out. People who may not write commands get no answer, or
// everybody could make the bot write.
//
// @relation(REV-009, REV-020, REV-032, scope=function)
func (i *Intake) obey(ctx context.Context, name string, id int64, comment platform.Spoken, given command.Command, slug string) (answer string, done bool, err error) {
	group := ""
	if !i.people.IsBlocked(ctx, i.settings.Block, comment.AuthorID, comment.Author) {
		if group, err = i.platform.Group(ctx, name, comment.Author, comment.AuthorID); err != nil {
			return "", false, err
		}
	}
	log := slog.With("repository", name, "number", comment.Number, "person", comment.Author, "command", given.String())
	if !contains(i.settings.Commands, group) {
		log.Info("this person may not use commands")
		return "", false, nil
	}
	log.Info("a command")
	if err := i.platform.MarkSeen(ctx, name, comment.ID); err != nil { // only a sign, the command does not depend on it
		log.Warn("no reaction to the comment", "error", err)
	}
	t, err := i.texts(ctx, name)
	if err != nil {
		return "", false, err
	}
	if _, isPaused, err := i.repositories.PausedSince(ctx, name); err != nil {
		return "", false, err
	} else if isPaused {
		return t.Say("ClawDigger is paused for this repository and has not carried out the command. Write it again when the pause ends."), false, nil
	}
	if given.Deep && !contains(i.settings.Deep, group) {
		return t.Say("You may not start a deep review here."), false, nil
	}
	answer, done, err = i.carryOut(ctx, name, id, comment, given, slug, t)
	if github.IsLasting(err) {
		log.Warn("the command was refused", "error", err)
		return t.Say("GitHub refused: {}", github.StatusOf(err)), false, nil
	}
	return answer, done, err // after other errors, the next look tries again
}

func (i *Intake) carryOut(ctx context.Context, name string, id int64, comment platform.Spoken, given command.Command, slug string, t texts.Texts) (string, bool, error) {
	switch given.Name {
	case "help":
		return help(t, slug, len(i.settings.Limits.Hard) > 0), true, nil
	case "review":
		job, head, err := i.request(ctx, name, id, comment.Number, given, comment.ID)
		if err != nil {
			return "", false, err
		}
		return t.Say("The review of commit {} is ordered (job {}).", head[:min(12, len(head))], job), true, nil
	}
	last, err := i.store.LastReview(ctx, id, comment.Number)
	if err != nil {
		return "", false, err
	}
	if last == 0 {
		return t.Say("There is no review yet. Start one with `{}`.", "@"+slug+" review"), false, nil
	}
	answer := t.Say("The guide is written again.")
	if given.Name == "resolve" {
		if answer, err = i.closeAll(ctx, name, comment.Number, t); err != nil {
			return "", false, err
		}
	}
	// Also brings the list of findings up to date.
	return answer, true, i.store.WriteAgain(ctx, last, comment.ID, given.Name == "guide", i.now())
}

// request a review by hand, also of a pull request that was already reviewed or merged. It gives the job and its commit.
//
// @relation(REV-009, REV-027, scope=function)
func (i *Intake) request(ctx context.Context, name string, id int64, number int, given command.Command, comment int64) (job int64, head string, err error) {
	pull, err := i.pull(ctx, name, id, number)
	if err != nil {
		return 0, "", err
	}
	job, _, err = i.queue.Review(ctx, name, id, pull, store.Order{Force: given.Force, Deep: given.Deep, Comment: comment}, nil)
	return job, pull.Head, err
}

// closeAll conversations that this service has begun.
func (i *Intake) closeAll(ctx context.Context, name string, number int, t texts.Texts) (string, error) {
	own, err := i.platform.OwnName(ctx)
	if err != nil {
		return "", err
	}
	remarks, err := i.platform.Remarks(ctx, name, number)
	if err != nil {
		return "", err
	}
	mine := map[int64]bool{}
	for _, remark := range remarks {
		mine[remark.ID] = remark.Author == own
	}
	talks, err := i.platform.Conversations(ctx, name, number)
	if err != nil {
		return "", err
	}
	count := 0
	for _, comment := range slices.Sorted(maps.Keys(talks)) {
		if !mine[comment] || talks[comment].Closed {
			continue
		}
		err := i.platform.CloseConversation(ctx, name, talks[comment].ID)
		if github.StatusOf(err) == http.StatusForbidden {
			slog.Warn("the conversations stay open", "repository", name, "number", number, "error", err)
			return t.Say("The conversations stay open: {}.", t.Say(`the GitHub App needs the permission "Contents: Read and write" for this`)), nil
		} else if err != nil {
			return "", err
		}
		count++
	}
	return t.Say("Closed conversations: {}.", count), nil
}

func help(t texts.Texts, slug string, hard bool) string {
	force := "also beyond the limits"
	if hard {
		force = "also beyond the soft limits"
	}
	lines := []string{t.Say("Commands, each at the beginning of a line:"), ""}
	for _, one := range [][2]string{{"review", "review what is new"}, {"review deep", "the whole change again with the better model"},
		{"review force", force}, {"guide", "write the guide again"}, {"resolve", "close all conversations of this bot"}} {
		lines = append(lines, fmt.Sprintf("- `@%s %s`: %s", slug, one[0], t.Say(one[1])))
	}
	return strings.Join(lines, "\n")
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return strings.TrimSuffix(line, "\r")
}

package intake

import (
	"context"
	"log/slog"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/approval"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
)

// mayHaveApprovals also as long as the settings are not known or may forbid approvals, because then the old ones have to
// go.
func mayHaveApprovals(settings *config.Review) bool {
	return settings == nil || settings.Enabled && (settings.Approve || settings.OnlyPeopleApprove)
}

func (i *Intake) ownApprovals(ctx context.Context, name string, number int) ([]platform.Approval, error) {
	own, err := i.platform.OwnName(ctx)
	if err != nil {
		return nil, err
	}
	all, err := i.platform.Approvals(ctx, name, number)
	mine := []platform.Approval{}
	for _, item := range all {
		if item.Author == own {
			mine = append(mine, item)
		}
	}
	return mine, err
}

// takeBackOld takes back the approvals of earlier commits. The platform is only asked about a commit that is new here.
// What fails is left to approve, which looks at every approval again.
//
// @relation(REV-011, scope=function)
func (i *Intake) takeBackOld(ctx context.Context, name string, id int64, pulls []platform.Pull) error {
	fresh := []platform.Pull{}
	for _, pull := range pulls {
		if i.seen[place{id, pull.Number}] != pull.Head {
			fresh = append(fresh, pull)
		}
	}
	if len(fresh) == 0 || !mayHaveApprovals(i.lastRead(ctx, name)) {
		return nil
	}
	for _, pull := range fresh {
		if err := i.takeBackBefore(ctx, name, pull); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.Warn("approvals of earlier commits stay for now", "repository", name, "number", pull.Number, "error", err)
			if !refused(err) {
				continue // the next look tries again
			}
		}
		i.seen[place{id, pull.Number}] = pull.Head
	}
	return nil
}

func (i *Intake) takeBackBefore(ctx context.Context, name string, pull platform.Pull) error {
	mine, err := i.ownApprovals(ctx, name, pull.Number)
	if err != nil {
		return err
	}
	_, err = i.ofNewestCommit(ctx, name, pull, mine)
	return err
}

// ofNewestCommit takes back the approvals of all other commits, and gives the rest.
func (i *Intake) ofNewestCommit(ctx context.Context, name string, pull platform.Pull, mine []platform.Approval) ([]platform.Approval, error) {
	here := []platform.Approval{}
	for _, item := range mine {
		if item.Commit == pull.Head {
			here = append(here, item)
		} else if item.Stands {
			if err := i.withdraw(ctx, name, pull.Number, item, approval.NewPush); err != nil {
				return nil, err
			}
		}
	}
	return here, nil
}

// approve what needs nothing any more, and take back approvals that do not hold any more.
//
// The platform is asked for the approvals every time, so what a person did there and what an interruption left counts. No
// webhook tells of the end of the checks, so settled says whether nothing is left that only another look finds.
//
// @relation(REV-011, REV-012, REV-088, scope=function)
func (i *Intake) approve(ctx context.Context, name string, id int64, pulls []platform.Pull) (settled bool, err error) {
	if len(pulls) == 0 {
		return true, nil
	}
	settings := i.lastRead(ctx, name)
	if !mayHaveApprovals(settings) {
		return true, nil
	}
	settled = true
	for _, pull := range pulls {
		decision, err := i.approveOne(ctx, name, id, pull, settings)
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if err != nil { // the others must not wait, one of them can have an old approval
			decision = approval.Decision{State: approval.Wait, Reason: "GitHub gave no usable answer.", Detail: err.Error()}
			if refused(err) {
				decision.State = approval.No
			}
		}
		at := place{id, pull.Number}
		if said := pull.Head + string(decision.State) + decision.Reason + decision.Detail; i.decided[at] != said {
			i.decided[at] = said
			slog.Info("approval", "repository", name, "number", pull.Number, "commit", pull.Head, "state", decision.State,
				"reason", decision.Reason, "detail", decision.Detail)
		}
		settled = settled && decision.State != approval.Wait
	}
	return settled, nil
}

// approveOne: without settings, only approvals of earlier commits go.
func (i *Intake) approveOne(ctx context.Context, name string, id int64, pull platform.Pull, settings *config.Review) (approval.Decision, error) {
	none := approval.Decision{}
	mine, err := i.ownApprovals(ctx, name, pull.Number)
	if err != nil {
		return none, err
	}
	here, err := i.ofNewestCommit(ctx, name, pull, mine)
	if err != nil {
		return none, err
	}
	standing := []platform.Approval{}
	for _, item := range here {
		if item.Stands && strings.HasPrefix(item.Text, approval.WithdrawnMark) { // an earlier look was interrupted
			if err := i.withdraw(ctx, name, pull.Number, item, ""); err != nil {
				return none, err
			}
		} else if item.Stands {
			standing = append(standing, item)
		}
	}
	for _, item := range here {
		if text, behind := i.unmarked[item.ID]; behind {
			if err := i.platform.RewriteReview(ctx, name, pull.Number, item.ID, text); err != nil {
				return none, err
			}
			delete(i.unmarked, item.ID)
			return approval.Decision{State: approval.Wait, Detail: "The text of an approval was behind."}, nil // until it is read again
		}
	}
	if settings == nil {
		return approval.Decision{State: approval.No, Detail: "The settings of the repository cannot be read."}, nil
	}
	if len(standing) == 0 {
		if _, isPaused, err := i.repositories.PausedSince(ctx, name); err != nil {
			return none, err
		} else if isPaused {
			return approval.Decision{State: approval.No, Reason: paused}, nil
		}
	}
	review, err := i.store.Written(ctx, id, pull.Number, pull.Head)
	if err != nil {
		return none, err
	}
	decision, err := approval.Decide(ctx, i.platform, name, pull, review, *settings)
	if err != nil {
		return none, err
	}
	switch {
	case decision.State == approval.No:
		for _, item := range standing {
			if err := i.withdraw(ctx, name, pull.Number, item, decision.Reason); err != nil {
				return none, err
			}
		}
	case decision.State == approval.Yes && len(standing) == 0:
		for _, item := range here {
			if strings.HasPrefix(item.Text, approval.Mark) {
				return approval.Decision{State: approval.No, Reason: "A person has dismissed the approval of this commit."}, nil
			}
		}
		t, err := i.texts(ctx, name)
		if err != nil {
			return none, err
		}
		return decision, i.platform.Approve(ctx, name, pull.Number, pull.Head, approval.Mark+"\n"+t.Say("No finding is open, all "+
			"conversations are closed, and the checks are green. Fixed rules decide about this approval, but they rely on a review by a "+
			"language model, which can be wrong."))
	}
	return decision, nil
}

// withdraw an approval. The text comes first. Otherwise, after an interruption, it would look as if a person had
// dismissed the approval, and the commit would never get another one. It is also true if the platform refuses to dismiss
// the approval.
func (i *Intake) withdraw(ctx context.Context, name string, number int, item platform.Approval, reason string) error {
	t, err := i.texts(ctx, name)
	if err != nil {
		return err
	}
	say := func(text string) string {
		if reason == "" {
			return t.Say(text)
		}
		return t.Say(text) + " " + t.Say(reason)
	}
	if !strings.HasPrefix(item.Text, approval.WithdrawnMark) {
		text := approval.WithdrawnMark + "\n" + say("ClawDigger does not approve this any more.")
		if err := i.platform.RewriteReview(ctx, name, number, item.ID, text); err != nil { // taking it back matters more
			slog.Warn("the approval keeps its text for now", "repository", name, "number", number, "error", err)
			i.unmarked[item.ID] = text
		}
	}
	return i.platform.Dismiss(ctx, name, number, item.ID, say("The approval was taken back."))
}

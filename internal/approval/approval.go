// Package approval decides whether the service approves a pull request. Only fixed rules, no model is asked.
//
// @relation(REV-011, scope=file)
package approval

import (
	"context"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
)

const (
	// Mark is the first line of an approval. A person who dismisses it leaves this line as it is.
	Mark = "<!-- clawdigger:approval -->"
	// WithdrawnMark is the first line of an approval that this service has taken back itself.
	WithdrawnMark = "<!-- clawdigger:withdrawn -->"
	// NewPush is a reason to take one back.
	NewPush = "There was a new push."
)

// State of a decision.
type State string

const (
	Yes  State = "yes"
	No   State = "no"
	Wait State = "wait" // as long as the review or the checks are not finished
)

// Decision about one commit.
type Decision struct {
	State  State  `json:"state"`
	Reason string `json:"reason"` // one of the fixed texts
	Detail string `json:"detail"` // only for the log
}

// Review is what an approval has to know of the newest review of a pull request.
type Review struct {
	Base    string   // from which commit on it has seen the change, empty: it does not hold for this commit
	State   string   // of writing it to the platform
	Verdict string   // empty: it has none yet
	Pending int      // open findings
	Unread  []string // files of the change that it does not read
	Busy    bool     // another review is to come
}

// Platform is asked for what can change at any time.
type Platform interface {
	OwnName(ctx context.Context) (string, error)
	Conversations(ctx context.Context, name string, number int) (map[int64]platform.Conversation, error)
	MergeBase(ctx context.Context, name, branch, head string) (string, error)
	ChangedFiles(ctx context.Context, name string, number int) ([]string, error)
	CI(ctx context.Context, name, commit string) (map[string]string, error)
}

func no(reason string) Decision { return Decision{State: No, Reason: reason} }

// Decide about the newest commit of a pull request. review is nil if there is none. What costs no request comes first.
//
// @relation(REV-088, REV-129, REV-136, scope=function)
func Decide(ctx context.Context, p Platform, name string, pull platform.Pull, review *Review, settings config.Review) (Decision, error) {
	switch {
	case settings.OnlyPeopleApprove:
		return no("As long as there is an unknown entry under approve, only a person approves pull requests here."), nil
	case !settings.Approve:
		return no(""), nil
	case pull.Fork:
		return no("The pull request comes from a fork."), nil
	case pull.Draft:
		return no("The pull request is a draft."), nil
	}
	if own, err := p.OwnName(ctx); err != nil {
		return Decision{}, err
	} else if pull.Author == own {
		return no("Nobody can approve a pull request of their own."), nil
	}
	waiting := review != nil && (review.Busy || review.State == "waiting")
	wait := Decision{State: Wait, Reason: "The review is not finished."}
	if review == nil || review.Base == "" {
		if waiting {
			return wait, nil
		}
		return no("There is no finished review of this commit."), nil
	}
	// While another review waits, perhaps for days, an approval that stands still has to go if something else is wrong.
	decision, err := ofReviewed(ctx, p, name, pull, *review, settings, waiting)
	if err == nil && waiting && decision.State == Yes {
		decision = wait
	}
	return decision, err
}

func ofReviewed(ctx context.Context, p Platform, name string, pull platform.Pull, review Review, settings config.Review, waiting bool) (Decision, error) {
	if !waiting && (review.State != "done" || review.Verdict == "") {
		return no("There is no finished review of this commit."), nil
	}
	if review.State == "done" && review.Pending > 0 {
		return no("There are open findings."), nil
	}
	talks, err := p.Conversations(ctx, name, pull.Number)
	if err != nil {
		return Decision{}, err
	}
	for _, talk := range talks {
		if !talk.Closed {
			return no("There are open conversations."), nil
		}
	}
	// With another target branch, the same commit can bring more changes than the review has seen.
	if base, err := p.MergeBase(ctx, name, pull.BaseBranch, pull.Head); err != nil {
		return Decision{}, err
	} else if base != review.Base {
		return no("The target branch is not the one of the review."), nil
	}
	if len(review.Unread) > 0 {
		return Decision{No, "The change contains files that the review does not read.", review.Unread[0]}, nil
	}
	files, err := p.ChangedFiles(ctx, name, pull.Number)
	if err != nil {
		return Decision{}, err
	}
	for _, path := range files {
		if Matches(path, settings.NotApproved) {
			return Decision{No, "The change contains files that only a person may approve.", path}, nil
		}
	}
	found, err := p.CI(ctx, name, pull.Head)
	if err != nil {
		return Decision{}, err
	}
	return ofChecks(found), nil
}

// ofChecks lets only known states pass.
func ofChecks(found map[string]string) Decision {
	running, passed := false, false
	for _, name := range slices.Sorted(maps.Keys(found)) {
		switch found[name] {
		case "passed":
			passed = true
		case "running":
			running = true
		case "skipped":
		default:
			return Decision{No, "The checks are not green.", name}
		}
	}
	switch {
	case running:
		return Decision{State: Wait, Reason: "The checks are not finished."}
	case !passed:
		return no("There are no checks.")
	}
	return Decision{State: Yes}
}

// Matches says whether one of the patterns covers a file, here without git, because there may be no copy of the repository.
//
// It covers at least what git covers with the same pattern in "ignore". In addition, a pattern always covers everything
// below a folder, and upper and lower case count as the same. So in doubt a person decides.
//
// @relation(REV-129, scope=function)
func Matches(path string, patterns []string) bool {
	return slices.ContainsFunc(patterns, func(pattern string) bool { return covers(pattern, path) })
}

var (
	named = regexp.MustCompile(`\[[^\]]*\[[:.=]`) // such as [[:digit:]], which is read in another way here
	signs = regexp.MustCompile(`\*\*/|\*\*|\*|\?|\\.|\[[!^]?\]?[^\]]*\]`)
	set   = regexp.MustCompile(`(?s)^\[([!^]?)(.+)\]$`)
	inSet = regexp.MustCompile(`[\\\[\]&~|^]`)
)

func covers(pattern, path string) bool {
	if named.MatchString(pattern) {
		return true
	}
	pattern = strings.TrimRight(pattern, "/")
	var expression strings.Builder
	end := 0
	for _, at := range signs.FindAllStringIndex(pattern, -1) {
		expression.WriteString(regexp.QuoteMeta(pattern[end:at[0]]) + sign(pattern[at[0]:at[1]]))
		end = at[1]
	}
	compiled, err := regexp.Compile(`(?is)\A(?:` + expression.String() + regexp.QuoteMeta(pattern[end:]) + `)(?:/.*)?\z`)
	if err != nil { // such as [z-a]
		return true
	}
	return compiled.MatchString(path)
}

func sign(part string) string {
	switch part {
	case "**/":
		return "(?:.*/)?"
	case "**":
		return ".*"
	case "*":
		return "[^/]*"
	case "?":
		return "[^/]"
	}
	if match := set.FindStringSubmatch(part); match != nil { // one of these characters
		not := ""
		if match[1] != "" {
			not = "^"
		}
		return "[" + not + inSet.ReplaceAllString(match[2], `\$0`) + "]"
	}
	return regexp.QuoteMeta(strings.TrimPrefix(part, `\`))
}

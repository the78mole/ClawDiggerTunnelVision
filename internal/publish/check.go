package publish

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/texts"
)

// duration is coarse for a long time, so that the text does not change every minute.
func duration(length time.Duration) string {
	minutes := max(1, int(math.Ceil(length.Minutes())))
	switch {
	case minutes > 90:
		return fmt.Sprint((minutes+59)/60, " h")
	case minutes > 10:
		minutes = (minutes + 4) / 5 * 5
	}
	return fmt.Sprint(minutes, " min")
}

// progress of a review, as the engine tells it.
type progress struct {
	Steps   []string
	Done    int
	Found   []string
	Dropped []string
	Decided bool
}

func readProgress(text string) (found progress) {
	if json.Unmarshal([]byte(text), &found) != nil || found.Done < 0 {
		return progress{}
	}
	return found
}

// steps gives the title and the list of the steps, or nothing for a review that has not come so far.
//
// @relation(REV-056, scope=function)
func (p progress) steps(t texts.Texts) (title, list string) {
	if p.Done >= len(p.Steps) {
		return "", ""
	}
	lines := make([]string, 0, len(p.Steps))
	for number, step := range p.Steps {
		step = t.Say(step)
		switch {
		case number < p.Done:
			step = "- ✅ " + step
		case number == p.Done:
			title = t.Say("Step {} of {}: {}", p.Done+1, len(p.Steps), step)
			step = "- ▶️ **" + step + "**"
		default:
			step = "- ▫️ " + step
		}
		lines = append(lines, step)
	}
	list = strings.Join(lines, "\n") + "\n\n"
	if found := p.candidates(t); found != "" {
		list += found + "\n\n"
	}
	return title, list
}

// candidates are the titles of what this review has found, also of what was dropped. Without the findings of earlier reviews.
func (p progress) candidates(t texts.Texts) string {
	count := len(p.Found) + len(p.Dropped)
	if count == 0 {
		return ""
	}
	title := t.Say("Candidates so far, before the counter-check: {}", count)
	if p.Decided {
		title = t.Say("Candidates: {}, dropped: {}", count, len(p.Dropped))
	}
	items := make([]string, 0, count)
	for _, one := range p.Found {
		items = append(items, "- "+line(one))
	}
	for _, one := range p.Dropped {
		items = append(items, "- ~~"+line(one)+"~~ · "+t.Say("dropped"))
	}
	return strings.Join(append([]string{"**" + title + "**", ""}, fitting(items, 30_000, t)...), "\n")
}

// check says what a job looks like among the checks of its commit, or nil if it has no place there. It never blocks a merge,
// and errors are not named, because their texts are meant for the log. command starts the review at once, and is empty if
// nothing does.
//
// @relation(REV-044, REV-072, scope=function)
func check(job store.Shown, t texts.Texts, now time.Time, command string) *platform.Check {
	log := t.Say("The log of the service has the reason.")
	comes := t.Say("The result comes into the pull request.")
	replaced := &platform.Check{Status: "completed", Conclusion: "skipped", Title: t.Say("Replaced by a newer review"), Summary: t.Say("Replaced by a newer review")}
	start := ""
	if command != "" {
		start = " " + t.Say("`{}` starts it at once.", command)
	}
	how := readProgress(job.Progress)
	running := func(otherwise, end string) *platform.Check {
		title, steps := how.steps(t)
		if title == "" {
			title = t.Say(otherwise)
		}
		return &platform.Check{Status: "in_progress", Title: title, Summary: steps + comes + end}
	}
	ended := func(conclusion, title, summary string) *platform.Check {
		return &platform.Check{Status: "completed", Conclusion: conclusion, Title: title, Summary: summary}
	}
	switch job.State {
	case "waiting":
		title, text := waits(job, t, now)
		return &platform.Check{Status: "queued", Title: title, Summary: text + start}
	case "running", "batch":
		return running("The review is running", start)
	case "skipped":
		return ended("skipped", t.Say("No review"), safe(plain(job.Reason)))
	case "refused":
		return ended("neutral", t.Say("No review"), safe(plain(job.Reason)))
	case "superseded":
		return replaced
	case "failed":
		return ended("neutral", t.Say("The review failed"), log)
	}
	if job.Verdict != "" {
		conclusion, summary := "success", t.Say("Open findings: {}", job.Pending)+". "+t.Say("This is only a hint, not an approval.")
		if job.Verdict == Recommended {
			conclusion = "neutral"
		}
		if found := how.candidates(t); found != "" {
			summary += "\n\n" + found
		}
		return ended(conclusion, t.Say(job.Verdict), summary)
	}
	switch job.Post {
	case "waiting":
		return running("The review is finished and is being written", "")
	case "failed":
		return ended("neutral", t.Say("The review could not be written"), log)
	case "", "skipped": // finished after somebody has deactivated the repository
		return ended("neutral", t.Say("No review"), t.Say("ClawDigger does not write here any more."))
	case "superseded":
		return replaced
	}
	return nil
}

func plain(reason string) string { return strings.TrimPrefix(reason, store.LimitMark) }

// waits says for what, and for how long.
//
// @relation(REV-055, REV-089, scope=function)
func waits(job store.Shown, t texts.Texts, now time.Time) (title, text string) {
	if job.Reason == store.Conflict {
		return t.Say("The review waits until the merge conflict is resolved"), t.Say("Then it starts by itself.")
	}
	if text = safe(plain(job.Reason)); text == "" {
		text = t.Say("It starts by itself.")
	}
	if job.Attempts > 0 && !strings.HasPrefix(job.Reason, store.LimitMark) { // has failed, and the reason is for the log
		text = t.Say("An attempt failed. The next one starts by itself.")
	}
	switch {
	case !job.Ready.After(now): // others are first. The job can be much older, from before a pause or while closed
		title = t.Say("The review has been waiting for {}", duration(now.Sub(job.Ready)))
	case job.Attempts > 0 || job.Reason != "":
		title = t.Say("Next attempt in about {}", duration(job.Ready.Sub(now)))
	default:
		title = t.Say("The review starts in about {}", duration(job.Ready.Sub(now)))
	}
	return title, text
}

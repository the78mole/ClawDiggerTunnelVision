package job

import (
	"fmt"
	"slices"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/analysers"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/kicad"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/review"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/vulnerabilities"
)

const onlyIgnored = "only generated or ignored files and data"

// look is what the coordinator hears about a plan.
type look struct {
	Unread []string `json:"unread"` // files of the change that the review does not read
	Same   bool     `json:"same"`   // not a single file is new since the last review, for example if only the target branch was merged
	Free   bool     `json:"free"`   // only packages are compared, without the model
	Skip   string   `json:"skip"`   // why there is nothing to review
	Lines  int      `json:"lines"`
}

// plan is what a review would look at, before it costs anything.
type plan struct {
	look
	snapshot  *snapshot.Snapshot
	change    *kicad.Change // nil: the review is skipped
	lookAgain bool          // whether the findings of the earlier review can be fixed by now
}

// planned: earlier are the open findings of the last review, and unread the files that it has not read, as they can be shown.
func planned(s *snapshot.Snapshot, settings *config.Review, earlier []review.Finding, lookAgain bool, unread []string) (*plan, error) {
	p := &plan{snapshot: s, lookAgain: lookAgain}
	if err := p.decide(settings, earlier, unread); err != nil || p.Skip != "" {
		return p, err
	}
	var err error
	if p.change, err = review.Readable(p.snapshot, settings); err != nil {
		return nil, err
	}
	omitted, err := p.change.Snapshot.OmittedFiles(review.Context) // nobody may approve what the model has not seen
	if err != nil {
		return nil, err
	}
	for _, name := range shown(omitted) {
		if !slices.Contains(p.Unread, name) {
			p.Unread = append(p.Unread, name)
		}
	}
	p.Lines, err = p.change.Size()
	return p, err
}

func (p *plan) decide(settings *config.Review, earlier []review.Finding, unread []string) error {
	s := p.snapshot
	all, err := s.AllFiles()
	if err != nil {
		return err
	}
	given := map[string]bool{}
	for _, name := range unread {
		given[name] = true
	}
	before := slices.DeleteFunc(slices.Clone(all), func(path string) bool { return !given[snapshot.Shown(path)] })
	now, err := s.UnreadFiles(before)
	if err != nil {
		return err
	}
	p.Unread = shown(now)
	touched, err := s.TouchedFiles()
	if err != nil {
		return err
	}
	p.Same = s.Since != "" && len(touched) == 0
	// What counts for the model. Packages are compared without it.
	options := s.Options
	options.Ignore = slices.Concat(settings.Ignore, review.Data)
	counting := s.With(options)
	if touched, err = counting.TouchedFiles(); err != nil || len(touched) > 0 {
		return err
	}
	moved, others := 0, 0 // findings in files that are not the same any more, and those of them that are not from lists
	if s.Since != "" {
		files, err := s.MovedFiles()
		if err != nil {
			return err
		}
		names := shown(files)
		for _, one := range earlier {
			if slices.Contains(names, one.Path) {
				moved++
				if one.Search != 0 || !analysers.WithList(one.Analyser) {
					others++
				}
			}
		}
	}
	concerned := moved > 0
	if !concerned {
		if concerned, err = vulnerabilities.Concerns(s); err != nil {
			return err
		}
	}
	switch {
	case others == 0 && concerned:
		p.snapshot, p.lookAgain, p.Free = counting, false, true // the other findings stay as they are
	case moved > 0:
	case s.Since == "":
		p.Skip = onlyIgnored
	default:
		p.Skip = "nothing new since the last review, except generated or ignored files and data"
	}
	return nil
}

// comparisonError: the packages could not be compared with the lists, and the review has nothing else to say.
type comparisonError string

func (e comparisonError) Error() string { return string(e) }

// nothingToSay is the reason why the review that only compared packages is not worth a word, or empty.
func (p *plan) nothingToSay(result *review.Result) (string, error) {
	if !p.Free || len(result.Fixed) > 0 || slices.ContainsFunc(result.Findings, func(one review.Finding) bool { return one.Origin == nil }) {
		return "", nil
	}
	var states strings.Builder
	failed := false
	for _, one := range result.Reports {
		if analysers.WithList(one.Tool) {
			fmt.Fprintf(&states, ", %s: %s", one.Tool, one.State)
			failed = failed || one.Failed()
		}
	}
	if failed {
		return "", comparisonError("the packages were not compared" + states.String())
	}
	return onlyIgnored + states.String(), nil
}

// shown are names that every program can read.
func shown(paths []string) []string {
	found := make([]string, len(paths))
	for i, path := range paths {
		found[i] = snapshot.Shown(path)
	}
	return found
}

// Package job does one review in a container that has nothing: no network, no keys, no database and no other repository.
//
// clawdigger-sandbox starts the program for every job. Its input and output are the connection to the coordinator, who sends the
// job and the commits that it needs. Everything else, such as an answer of the model, this package has to ask for, and the
// coordinator decides every time, see the package engine. If the connection ends, so does this.
//
// First comes a line with the job and the size of the pack with the commits, then the pack. After that, both sides write one
// JSON object per line: {"ask": ...} here, and {"answer": ...} or {"error": ...} there. The last line here has "result" or
// "failed".
//
// @relation(REV-903, scope=file)
package job

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/analysers"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/report"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/review"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/run"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/texts"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/vulnerabilities"
)

const unpackTime = 10 * time.Minute // for the commits

// order of the coordinator, see engine.Job.
type order struct {
	Base        string           `json:"base"`
	Head        string           `json:"head"`
	Since       string           `json:"since"`
	Settings    config.Review    `json:"settings"`
	Earlier     []review.Finding `json:"earlier"`
	Unread      []string         `json:"unread"`
	LookAgain   bool             `json:"look_again"`
	Description string           `json:"description"`
	Marker      string           `json:"marker"`
	Guide       string           `json:"guide"`
	OnlyGuide   bool             `json:"only_guide"`
	CacheHour   bool             `json:"cache_hour"`
	Pack        int64            `json:"pack"`
	// Only for whole repositories.
	Whole string                     `json:"whole"`
	Files []string                   `json:"files"`
	Done  []json.RawMessage          `json:"done"`
	About map[string]json.RawMessage `json:"about"`
}

// The steps in the review of a whole repository.
const (
	split   = "split"
	combine = "combine"
)

// Do the job that comes over a connection. An error means that the coordinator did not get a last line.
func Do(ctx context.Context, from io.Reader, to io.Writer) error {
	folder, remove, err := snapshot.Folder()
	if err != nil {
		return err
	}
	defer remove()
	j := &job{channel: &channel{bufio.NewReaderSize(from, 64<<10), to}, repository: filepath.Join(folder, "repository")}
	j.check = analysers.Through(j.exchange)
	last, err := j.last(ctx, func() error {
		if err := j.read(&j.order); err != nil {
			return err
		}
		return j.unpack(ctx)
	})
	if err != nil {
		return err
	}
	return j.tell(last)
}

// last is the last message to the coordinator. Without one, there is an error.
func (j *job) last(ctx context.Context, begin func() error) (any, error) {
	var result any
	err := run.Safely("review", func() (err error) {
		if err = begin(); err == nil {
			result, err = j.work(ctx)
		}
		return err
	})
	var (
		model      *review.ModelError
		repository *snapshot.Error
		comparison comparisonError
		failed     string
	)
	switch {
	case err == nil:
		return map[string]any{"result": result}, nil
	case errors.As(err, &model):
		failed = "ProviderError: " + model.Text
	case errors.As(err, &repository):
		failed = "SnapshotError: " + repository.Text
	case errors.As(err, &comparison):
		failed = "ComparisonError: " + string(comparison)
	default:
		return nil, err
	}
	return map[string]string{"failed": failed}, nil
}

// job is one of them at work.
type job struct {
	*channel
	order
	repository string
	check      analysers.CheckFunc
}

// outcome is what the coordinator keeps. With Guide there is one, which is null if the model gave no answer.
type outcome struct {
	Review   any              `json:"review"`
	Text     string           `json:"text"`
	Lines    int              `json:"lines"`
	Findings int              `json:"findings"`
	Guide    *json.RawMessage `json:"guide,omitempty"`
}

func kept(result *review.Result) *outcome {
	return &outcome{Review: result, Text: result.Markdown(), Lines: result.ReviewedLines, Findings: len(result.Findings)}
}

// work gives the review with its guide, or why there is none. With OnlyGuide, just that.
func (j *job) work(ctx context.Context) (any, error) {
	if j.Whole != "" {
		return j.wholeRepository(ctx)
	}
	options := snapshot.Options{Ignore: j.Settings.Ignore}
	if j.OnlyGuide {
		changed, err := snapshot.Open(ctx, j.repository, j.Base, j.Head, options)
		if err != nil {
			return nil, err
		}
		guide := json.RawMessage("null")
		if touched, err := changed.TouchedFiles(); err != nil {
			return nil, err
		} else if len(touched) > 0 {
			if guide, err = j.describe(ctx, changed); err != nil {
				return nil, err
			}
		}
		return map[string]json.RawMessage{"guide": guide}, nil
	}
	options.Since = j.Since
	s, err := snapshot.Open(ctx, j.repository, j.Base, j.Head, options)
	if err != nil {
		return nil, err
	}
	p, err := planned(s, &j.Settings, j.Earlier, j.LookAgain, j.Unread)
	if err != nil {
		return nil, err
	}
	known, err := j.plan(p.look)
	if err != nil {
		return nil, err
	}
	if p.Skip != "" {
		return map[string]string{"skip": p.Skip}, nil
	}
	work := j.review(p.snapshot, known)
	work.Change, work.Description, work.Earlier, work.LookAgain, work.Packages = p.change, j.Description, j.Earlier, p.lookAgain, j.packages()
	result, err := work.Run(ctx)
	if err != nil {
		return nil, err
	}
	if skip, err := p.nothingToSay(result); err != nil || skip != "" {
		return map[string]string{"skip": skip}, err
	}
	made := kept(result)
	// Without the model, the description of an earlier review still fits the code.
	if j.Guide != "" && result.Usage.Calls > 0 {
		guide, err := j.describe(ctx, s.WithoutSince())
		if err != nil {
			return nil, err
		}
		made.Guide = &guide
	}
	return made, nil
}

// review has what every review needs.
func (j *job) review(s *snapshot.Snapshot, known map[string]string) review.Order {
	return review.Order{
		Snapshot: s, Settings: j.Settings, Model: j.model(j.Settings.Model, j.Settings.Effort, j.CacheHour, false), Marker: j.Marker,
		Texts: texts.New(j.Settings.Language, known), Progress: j.progress,
		Analyse: func(ctx context.Context, s *snapshot.Snapshot) ([]report.Report, error) {
			return analysers.Run(ctx, s, j.check, j.Settings.Rules)
		},
	}
}

// model that the coordinator asks. It checks every request and pays for it.
func (j *job) model(name, effort string, hour, guide bool) *review.Model {
	return &review.Model{Name: name, Effort: effort, Hour: hour, Send: func(_ context.Context, request json.RawMessage) (*review.Answer, error) {
		return j.message(request, guide)
	}}
}

// packages are compared with lists. The coordinator fetches them, and the analysers only read them.
func (j *job) packages() *vulnerabilities.Finder {
	return &vulnerabilities.Finder{Check: j.check, Refresh: func(_ context.Context, name string) (string, error) {
		day, err := j.list(name)
		var no refused
		if errors.As(err, &no) {
			return "", &analysers.OutputError{Text: string(no)}
		}
		return day, err
	}}
}

// describe gives the reviewer's guide, or null if the model gives no answer. The review is complete without it, so only the end
// of the connection is an error.
//
// @relation(REV-006, scope=function)
func (j *job) describe(ctx context.Context, s *snapshot.Snapshot) (json.RawMessage, error) {
	var data []byte
	err := run.Safely("guide", func() error {
		change, err := review.Readable(s, &j.Settings)
		if err != nil {
			return err
		}
		guide, err := review.Guide(ctx, j.model(j.Guide, "medium", false, true), change, j.Description, j.Settings.Language, j.Marker)
		if err == nil {
			data, err = json.Marshal(guide)
		}
		return err
	})
	if errors.Is(err, errEnded) || ctx.Err() != nil {
		return nil, err
	}
	if err != nil {
		slog.Warn("no description of the change", "error", err)
		return json.RawMessage("null"), nil
	}
	return data, nil
}

// wholeRepository does one step in the review of a whole repository: split it into parts, review the files of one part, or
// combine the results of all parts, without the model.
//
// @relation(REV-120, scope=function)
func (j *job) wholeRepository(ctx context.Context) (any, error) {
	s, err := review.Whole(ctx, j.repository, j.Head, &j.Settings, nil)
	if err != nil {
		return nil, err
	}
	if j.Whole == split {
		parts, large, err := review.Split(s, &j.Settings)
		found := make([]review.Part, len(parts))
		for i, one := range parts {
			found[i] = review.Part{Lines: one.Lines, Files: shown(one.Files)}
		}
		return map[string]any{"parts": found, "left_out": shown(large)}, err
	}
	known, err := j.plan(look{Unread: []string{}, Free: j.Whole == combine})
	if err != nil {
		return nil, err
	}
	if j.Whole == combine {
		result, err := review.Combine(ctx, j.Done, s, &j.Settings, texts.New(j.Settings.Language, known), j.packages())
		if err != nil {
			return nil, err
		}
		made := kept(result)
		made.Review, err = with(result, j.About)
		return made, err
	}
	if s, err = j.part(ctx, s); err != nil {
		return nil, err
	}
	work := j.review(s, known)
	work.LookAgain = true
	if work.Change, err = review.Readable(s, &j.Settings); err != nil {
		return nil, err
	}
	result, err := work.Run(ctx)
	if err != nil {
		return nil, err
	}
	return kept(result), nil
}

// part of the repository with the files of the order. Their names are as they were shown.
func (j *job) part(ctx context.Context, all *snapshot.Snapshot) (*snapshot.Snapshot, error) {
	names, err := all.Names()
	if err != nil {
		return nil, err
	}
	wanted := map[string]bool{}
	for _, name := range j.Files {
		wanted[name] = true
	}
	var files []string
	for _, name := range names {
		if wanted[snapshot.Shown(name)] {
			files = append(files, name)
		}
	}
	if len(files) == 0 { // without any, a snapshot has all
		return nil, &snapshot.Error{Text: "the part has no files"}
	}
	return review.Whole(ctx, j.repository, j.Head, &j.Settings, files)
}

// with adds what only the coordinator knows about a combined result.
func with(result *review.Result, about map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	data, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	var found map[string]json.RawMessage
	if err := json.Unmarshal(data, &found); err != nil {
		return nil, err
	}
	for name, value := range about {
		found[name] = value
	}
	return found, nil
}

// unpack the commits as a bare repository. Nothing is checked out.
func (j *job) unpack(ctx context.Context) error {
	if j.Pack < 0 {
		return errors.New("the coordinator sends a pack without a size")
	}
	pack := &io.LimitedReader{R: j.from, N: j.Pack}
	for _, one := range []struct {
		name      string
		arguments []string
		given     io.Reader
	}{{"init", []string{"init", "-q", "--bare", j.repository}, nil}, {"index-pack", []string{"-C", j.repository, "index-pack", "--stdin"}, pack}} {
		within, cancel := context.WithTimeout(ctx, unpackTime)
		command := exec.CommandContext(within, "git", append([]string{"-c", "core.hooksPath=" + os.DevNull}, one.arguments...)...)
		var problem bytes.Buffer
		command.Stdin, command.Stderr = one.given, &problem
		err := command.Run()
		cancel()
		if one.given != nil { // git stops reading at the first mistake
			_, _ = io.Copy(io.Discard, pack)
			if pack.N > 0 {
				return errEnded
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			said := strings.TrimSpace(strings.ReplaceAll(snapshot.Decode(problem.Bytes()), j.repository, "the repository"))
			return &snapshot.Error{Text: fmt.Sprintf("git %s: %s", one.name, characters.First(said, 300))}
		}
	}
	return nil
}

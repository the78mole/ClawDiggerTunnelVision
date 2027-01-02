package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/described"
)

const (
	maxLine     = 64 << 20 // files for an analyser are the longest
	maxRequests = 400      // to the model
	maxLines    = 5000
	guideEffort = "medium"
	maxParts    = 10_000
)

// Job for the engine. The pack with the commits follows it.
type Job struct {
	Base        string          `json:"base"`
	Head        string          `json:"head"`
	Since       string          `json:"since"`    // head of the last review, or empty
	Settings    json.RawMessage `json:"settings"` // of the repository
	Earlier     json.RawMessage `json:"earlier"`  // open findings of the last review
	Unread      []string        `json:"unread"`   // files that it has not read
	LookAgain   bool            `json:"look_again"`
	Description string          `json:"description"`
	Marker      string          `json:"marker"` // random, so that no file can pretend to be something else
	Guide       string          `json:"guide"`  // model for the reviewer's guide, empty: nobody needs one
	OnlyGuide   bool            `json:"only_guide"`
	CacheHour   bool            `json:"cache_hour"`
	Pack        int64           `json:"pack"`
	// Only for whole repositories, which have no base.
	Whole Step              `json:"whole"`
	Files []string          `json:"files,omitempty"` // of the part
	Done  []json.RawMessage `json:"done,omitempty"`  // results of the parts to combine
	About any               `json:"about,omitempty"` // goes into the combined result
}

// Step in the review of a whole repository.
type Step string

// The steps. Only Review asks the model.
const (
	Split   Step = "split" // into parts
	Review  Step = "part"
	Combine Step = "combine" // the results of the parts
)

// Part of a whole repository.
type Part struct {
	Lines int      `json:"lines"`
	Files []string `json:"files"`
}

// Plan is what the engine wants to look at.
type Plan struct {
	Unread []string `json:"unread"`
	Same   bool     `json:"same"` // no file is new since the last review
	Free   bool     `json:"free"` // without the model
	Skip   string   `json:"skip"` // why there is nothing to review
	Lines  int      `json:"lines"`
}

// Progress for people.
type Progress struct {
	Steps   []string `json:"steps"`
	Done    int      `json:"done"`
	Found   []string `json:"found"`
	Dropped []string `json:"dropped"`
	Decided bool     `json:"decided"`
}

// Result of a review. With Skip there is none.
type Result struct {
	Skip     string          `json:"skip"`
	Review   json.RawMessage `json:"review"`
	Text     string          `json:"text"`
	Lines    int             `json:"lines"`
	Findings int             `json:"findings"`
	Guide    json.RawMessage `json:"guide"` // null: the model gave no answer, missing: it was not asked
	// Only of Split.
	Parts   []Part   `json:"parts"`
	LeftOut []string `json:"left_out"` // files that are too large
}

// Answer of the model.
type Answer struct {
	Message json.RawMessage `json:"message"`
	Batched bool            `json:"batched"`
}

// Check is the work for one analyser.
type Check struct {
	Number int `json:"number"`
	// Files have their content in Base64. Nothing here reads them: a name that is no text would change, and two become one.
	Files json.RawMessage `json:"files"`
}

// Host gives the engine what it cannot get by itself. An error of the type Refused is told to the engine, which can go on
// without. Every other one ends the review, and comes back from Run.
type Host interface {
	// Plan decides whether the review begins, and gives the texts of its language.
	Plan(ctx context.Context, plan Plan) (texts map[string]string, err error)
	Message(ctx context.Context, request *Request) (*Answer, error)
	// Guide is a question for the reviewer's guide. A review is complete without it.
	Guide(ctx context.Context, request *Request) (*Answer, error)
	Check(ctx context.Context, check Check) (json.RawMessage, error)
	List(ctx context.Context, name string) (string, error)
	Progress(ctx context.Context, progress Progress) error
}

// Refused says why the engine does not get something.
type Refused string

func (r Refused) Error() string { return string(r) }

// Failed is the reason of the engine why there is no review.
type Failed string

func (f Failed) Error() string { return string(f) }

// ErrBroken means that the engine has not kept to the rules, or has ended without a result.
var ErrBroken = errors.New("the engine has ended without a result")

type line struct {
	Ask      string          `json:"ask"`
	Tell     string          `json:"tell"`
	Request  json.RawMessage `json:"request"`
	Guide    bool            `json:"guide"` // what the request is for
	Job      *Check          `json:"job"`
	Name     string          `json:"name"`
	Progress *Progress       `json:"progress"`
	Result   *Result         `json:"result"`
	Failed   *string         `json:"failed"`
	Plan
}

// Run leads one review over a connection to a container, and ends the connection. After a result, everything of the
// review is gone there.
func Run(ctx context.Context, connection net.Conn, job Job, pack io.Reader, policy Policy, host Host) (*Result, error) {
	defer connection.Close()
	defer context.AfterFunc(ctx, func() { _ = connection.Close() })()
	first, err := json.Marshal(job)
	if err != nil {
		return nil, err
	}
	result, err := (&session{connection: connection, lines: bufio.NewReaderSize(connection, 64<<10), policy: policy, host: host,
		guide: Policy{Model: job.Guide, Effort: guideEffort, Small: true}, onlyGuide: job.OnlyGuide, whole: job.Whole}).
		run(ctx, append(first, '\n'), io.LimitReader(pack, job.Pack))
	if ctx.Err() != nil {
		return nil, ctx.Err() // the reason why the connection has ended
	}
	return result, err
}

type session struct {
	connection net.Conn
	lines      *bufio.Reader
	policy     Policy
	host       Host
	guide      Policy
	onlyGuide  bool // there is no review, so no plan either
	whole      Step
	planned    bool
	requests   int
}

func (s *session) run(ctx context.Context, job []byte, pack io.Reader) (*Result, error) {
	if _, err := s.connection.Write(job); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBroken, err)
	}
	if _, err := io.Copy(s.connection, pack); err != nil {
		return nil, fmt.Errorf("the commits did not reach the engine: %w", err)
	}
	for range maxLines {
		next, err := s.read()
		if err != nil {
			return nil, err
		}
		switch {
		case next.Failed != nil || next.Result != nil:
			return s.end(next)
		case next.Tell == "progress" && next.Progress != nil:
			err = s.host.Progress(ctx, *next.Progress)
		case next.Ask != "":
			err = s.answer(ctx, next)
		default:
			err = fmt.Errorf("%w: an unknown message", ErrBroken)
		}
		if err != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("%w: too many messages", ErrBroken)
}

// end waits until everything of the review is gone. Nothing may follow the last message.
func (s *session) end(last *line) (*Result, error) {
	_ = s.connection.SetReadDeadline(time.Now().Add(time.Minute))
	if _, err := s.lines.ReadByte(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: it goes on after its result", ErrBroken)
	}
	if last.Failed != nil {
		return nil, Failed(short(*last.Failed))
	}
	if s.onlyGuide {
		if !isGuide(last.Result.Guide) {
			return nil, fmt.Errorf("%w: an unreadable guide", ErrBroken)
		}
		return &Result{Guide: last.Result.Guide}, nil
	}
	if s.whole == Split {
		if !areParts(last.Result.Parts) {
			return nil, fmt.Errorf("%w: unreadable parts", ErrBroken)
		}
		return &Result{Parts: last.Result.Parts, LeftOut: last.Result.LeftOut}, nil
	}
	if s.whole != "" && (last.Result.Skip != "" || last.Result.Guide != nil) {
		return nil, fmt.Errorf("%w: a part is never skipped", ErrBroken)
	}
	if last.Result.Guide != nil && !isGuide(last.Result.Guide) {
		return nil, fmt.Errorf("%w: an unreadable guide", ErrBroken)
	}
	if !s.planned || last.Result.Skip == "" && !isObject(last.Result.Review) || last.Result.Lines < 0 || last.Result.Findings < 0 {
		return nil, fmt.Errorf("%w: an unreadable result", ErrBroken)
	}
	last.Result.Skip = short(last.Result.Skip)
	if last.Result.Skip == "" {
		// The next review reads the findings again, so what is no finding must not get into the database.
		var review struct {
			Findings []map[string]json.RawMessage `json:"findings"`
		}
		if json.Unmarshal(last.Result.Review, &review) != nil || len(review.Findings) != last.Result.Findings ||
			slices.ContainsFunc(review.Findings, func(one map[string]json.RawMessage) bool { return one == nil }) {
			return nil, fmt.Errorf("%w: unreadable findings", ErrBroken)
		}
	}
	return last.Result, nil
}

func (s *session) answer(ctx context.Context, asked *line) error {
	found, err := s.find(ctx, asked)
	var refused Refused
	reply := map[string]any{"answer": found}
	if errors.As(err, &refused) {
		reply = map[string]any{"error": string(refused)}
	} else if err != nil {
		return err
	}
	raw, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	if _, err := s.connection.Write(append(raw, '\n')); err != nil {
		return fmt.Errorf("%w: %w", ErrBroken, err)
	}
	return nil
}

func (s *session) find(ctx context.Context, asked *line) (any, error) {
	if s.whole == Split || s.whole != "" && asked.Ask == "message" && (s.whole == Combine || asked.Guide) {
		return nil, fmt.Errorf("%w: this step does not need that", ErrBroken)
	}
	// The limits are checked with the plan, so nothing that costs money may come before it.
	if s.onlyGuide && !(asked.Ask == "message" && asked.Guide) || !s.onlyGuide && s.planned == (asked.Ask == "plan") {
		return nil, fmt.Errorf("%w: messages in the wrong order", ErrBroken)
	}
	switch asked.Ask {
	case "plan":
		if asked.Lines < 0 {
			return nil, fmt.Errorf("%w: an impossible plan", ErrBroken)
		}
		asked.Skip = short(asked.Skip)
		s.planned = true
		texts, err := s.host.Plan(ctx, asked.Plan)
		if texts == nil {
			texts = map[string]string{}
		}
		return map[string]any{"texts": texts}, err
	case "message":
		if s.requests++; s.requests > maxRequests {
			return nil, fmt.Errorf("%w: too many requests to the model", ErrBroken)
		}
		policy, send := s.policy, s.host.Message
		if asked.Guide {
			policy, send = s.guide, s.host.Guide
		}
		request, err := policy.Read(asked.Request)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrBroken, err)
		}
		return send(ctx, request)
	case "check":
		if asked.Job == nil || asked.Job.Number < 0 || !isObject(asked.Job.Files) {
			return nil, fmt.Errorf("%w: no analyser", ErrBroken)
		}
		return s.host.Check(ctx, *asked.Job)
	case "list":
		return s.host.List(ctx, asked.Name)
	}
	return nil, fmt.Errorf("%w: an unknown question", ErrBroken)
}

// areParts says whether these can be reviewed one by one. There can be none.
func areParts(parts []Part) bool {
	return len(parts) <= maxParts && !slices.ContainsFunc(parts, func(one Part) bool {
		return one.Lines < 0 || len(one.Files) == 0 || slices.Contains(one.Files, "")
	})
}

// isGuide reads what the publisher will read. null is one, too: the model gave no answer.
func isGuide(raw json.RawMessage) bool {
	var found *described.Guide
	var has struct{ Summary *string }
	return raw != nil && json.Unmarshal(raw, &found) == nil && json.Unmarshal(raw, &has) == nil && (found == nil || has.Summary != nil)
}

func (s *session) read() (*line, error) {
	var whole []byte
	for {
		part, err := s.lines.ReadSlice('\n')
		if len(whole)+len(part) > maxLine {
			return nil, fmt.Errorf("%w: a message is too long", ErrBroken)
		}
		whole = append(whole, part...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			return nil, ErrBroken
		}
		break
	}
	found := &line{}
	if err := json.Unmarshal(whole, found); err != nil {
		return nil, fmt.Errorf("%w: an unreadable message", ErrBroken)
	}
	return found, nil
}

func short(text string) string {
	if runes := []rune(text); len(runes) > 500 {
		return string(runes[:500])
	}
	return text
}

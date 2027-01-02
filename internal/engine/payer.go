package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/claude"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/model"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/money"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
)

const (
	// A reservation ends after store.RequestLife, so the request has to be over by then.
	patience  = store.RequestLife - time.Minute
	batchPoll = time.Minute
	// How long to wait if the API has a problem.
	apiPause = 5 * time.Minute
)

// Pause ends the connection. The review goes on later, with the answers so far.
type Pause struct {
	Until  time.Time // zero: never
	Reason string
	API    bool // the API has a problem, which may not go away
	Limit  bool // has no room
	Hard   bool // is the limit, so no command helps
}

func (p *Pause) Error() string { return "the review pauses: " + p.Reason }

// Claude is the API.
type Claude interface {
	Send(ctx context.Context, request []byte) (*claude.Message, error)
	CreateBatch(ctx context.Context, request []byte) (string, error)
	Ended(ctx context.Context, batch string) (bool, error)
	Cancel(ctx context.Context, batch string) (bool, error)
	Result(ctx context.Context, batch string) (claude.Result, error)
}

// Payer asks the model for one review. Before every request it makes sure that the limits have room for it, and after it
// writes down what it has cost.
//
// It keeps every answer. After an interruption the engine begins again and asks the same, and gets the answers from here
// until it asks something new.
type Payer struct {
	Store  *store.Store
	Claude Claude
	Lease  store.Lease
	Part   int
	Limits store.Limits
	Model  string
	Batch  bool // half the price, and an unknown delay
	Hurry  bool // takes back what lies in a batch
	Now    func() time.Time
	// Price of all answers so far as if there were no batches, also of those that were kept from before.
	Price money.Money
	step  int
}

// kept is a question with its answer, or with the batch that will have it.
type kept struct {
	Question string  `json:"question"`
	Batch    string  `json:"batch,omitempty"`
	Answer   *Answer `json:"answer,omitempty"`
	Price    int64   `json:"price,omitempty"` // in millionths of a dollar, as if there were no batches
}

// Waits is a Pause if the next answer is still to come in a batch. So nobody starts the engine for nothing.
func (p *Payer) Waits(ctx context.Context) error {
	data, err := p.Store.LastAnswer(ctx, p.Lease.Job, p.Part)
	if errors.Is(err, store.ErrUnknown) || p.Hurry {
		return nil
	} else if err != nil {
		return err
	}
	var last kept
	if err := json.Unmarshal(data, &last); err != nil || last.Batch == "" || last.Answer != nil {
		return err
	}
	if ended, err := p.Claude.Ended(ctx, last.Batch); isGone(err) || err == nil && ended {
		return nil
	} else if err != nil {
		return p.unreachable(ctx, err)
	}
	return p.waiting()
}

// Message gives the answer to the next request of the engine.
func (p *Payer) Message(ctx context.Context, request *Request) (*Answer, error) {
	at := store.Place{Part: p.Part, Step: p.step}
	p.step++
	sum := sha256.Sum256(request.Body)
	question := hex.EncodeToString(sum[:])
	known, err := p.load(ctx, at)
	if err != nil {
		return nil, err
	}
	if known.Question != question { // such as after a change of the lists
		if known.Batch != "" {
			if err := p.Store.TakeBack(ctx, p.Lease, known.Batch, at); err != nil {
				return nil, err
			}
		}
		known = kept{}
	}
	if known.Answer != nil {
		p.Price += money.Money(known.Price)
		return known.Answer, nil
	}
	if known.Batch != "" {
		answer, err := p.fetch(ctx, at, known)
		if answer != nil || err != nil {
			return answer, err
		}
	}
	if p.Batch && !p.Hurry && known.Batch == "" {
		return nil, p.order(ctx, at, question, request)
	}
	return p.send(ctx, at, question, request)
}

func (p *Payer) load(ctx context.Context, at store.Place) (found kept, err error) {
	data, err := p.Store.Answer(ctx, p.Lease.Job, at.Part, at.Step)
	if errors.Is(err, store.ErrUnknown) {
		return kept{}, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &found)
	}
	return found, err
}

// reserve makes sure that the limits have room.
func (p *Payer) reserve(ctx context.Context, most money.Money) error {
	verdict, err := p.Store.Request(ctx, p.Lease, most, p.Limits, p.Now())
	if err != nil {
		return err
	}
	if !verdict.Start {
		return &Pause{Until: verdict.Ready, Reason: verdict.Reason, Limit: true, Hard: verdict.Hard}
	}
	return nil
}

// paid writes down an answer and its cost, also if the review ends in this moment.
func (p *Payer) paid(ctx context.Context, at store.Place, question, batch string, message *claude.Message) (*Answer, error) {
	cost, err := model.Cost(p.Model, message.Usage, batch != "")
	if err != nil {
		return nil, err
	}
	price, err := model.Cost(p.Model, message.Usage, false)
	if err != nil {
		return nil, err
	}
	p.Price += price
	answer := &Answer{Message: message.Data, Batched: batch != ""}
	data, err := json.Marshal(kept{Question: question, Answer: answer, Price: int64(price)})
	if err != nil {
		return nil, err
	}
	return answer, p.Store.Paid(context.WithoutCancel(ctx), p.Lease, batch, usedBy(p.Model, message.Usage), cost, at, data, p.Now())
}

func usedBy(name string, usage model.Usage) store.Used {
	return store.Used{Model: name, Input: usage.Input + usage.Write + usage.Read, Output: usage.Output}
}

func (p *Payer) send(ctx context.Context, at store.Place, question string, request *Request) (*Answer, error) {
	if err := p.reserve(ctx, request.Most); err != nil {
		return nil, err
	}
	within, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	message, failed := p.Claude.Send(within, request.Body)
	if failed == nil {
		return p.paid(ctx, at, question, "", message)
	}
	cost, used := money.Money(0), store.Used{Model: p.Model}
	if message != nil {
		used = usedBy(p.Model, message.Usage)
		var err error
		if cost, err = model.Cost(p.Model, message.Usage, false); err != nil {
			return nil, err
		}
	}
	if err := p.Store.Spend(context.WithoutCancel(ctx), p.Lease, used, cost, p.Now()); err != nil {
		return nil, err
	}
	return nil, p.problem(ctx, failed)
}

// order puts the request into a batch. Its answer comes later.
func (p *Payer) order(ctx context.Context, at store.Place, question string, request *Request) error {
	if err := p.reserve(ctx, request.MostInBatch); err != nil {
		return err
	}
	within, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	id, failed := p.Claude.CreateBatch(within, request.Body)
	always := context.WithoutCancel(ctx)
	if failed != nil {
		cost := money.Money(0)
		var api *claude.Error
		if !errors.As(failed, &api) || !api.NotSent && (api.Status == 0 || api.Status >= 500 && api.Status != 529) {
			// The batch can exist, and nobody knows its ID. So it counts with the most that it can cost.
			cost = request.MostInBatch
		}
		if err := p.Store.Spend(always, p.Lease, store.Used{Model: p.Model}, cost, p.Now()); err != nil {
			return err
		}
		return p.problem(ctx, failed)
	}
	data, err := json.Marshal(kept{Question: question, Batch: id})
	if err != nil {
		return err
	}
	if err := p.Store.Ordered(always, p.Lease, store.Batch{ID: id, Job: p.Lease.Job, Model: p.Model}, request.MostInBatch, at, data); err != nil {
		return err
	}
	return p.waiting()
}

func (p *Payer) waiting() error {
	return &Pause{Until: p.Now().Add(batchPoll), Reason: "the answer comes in a batch"}
}

// fetch gives the answer of a batch, or nil if the request has to go out again.
func (p *Payer) fetch(ctx context.Context, at store.Place, known kept) (*Answer, error) {
	ended, err := p.Claude.Ended(ctx, known.Batch)
	if err == nil && !ended {
		if p.Hurry {
			return nil, p.Store.TakeBack(ctx, p.Lease, known.Batch, at)
		}
		return nil, p.waiting()
	}
	var result claude.Result
	if err == nil {
		result, err = p.Claude.Result(ctx, known.Batch)
	}
	if isGone(err) {
		result, err = claude.Result{Failed: "it no longer exists"}, nil
	}
	if err != nil {
		return nil, p.unreachable(ctx, err)
	}
	if result.Message != nil {
		return p.paid(ctx, at, known.Question, known.Batch, result.Message)
	}
	// The API takes no money for an error, and for what the model has not begun with.
	if err := p.Store.Paid(ctx, p.Lease, known.Batch, store.Used{Model: p.Model}, 0, at, []byte("{}"), p.Now()); err != nil {
		return nil, err
	}
	if result.Failed != "" {
		return nil, Refused("the batch failed: " + result.Failed)
	}
	return nil, nil //nolint:nilnil // described above
}

// unreachable is a pause also after an error that stays, such as a wrong key: the batch is there, and will cost something.
func (p *Payer) unreachable(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return &Pause{Until: p.Now().Add(apiPause), Reason: err.Error(), API: true}
}

func isGone(err error) bool {
	var api *claude.Error
	return errors.As(err, &api) && api.Status == 404
}

// problem decides whether the review can go on later, or the engine has to know.
func (p *Payer) problem(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var api *claude.Error
	if errors.As(err, &api) && !api.Temporary() {
		return Refused(api.Error())
	}
	return &Pause{Until: p.Now().Add(apiPause), Reason: err.Error(), API: true}
}

// Settle cancels the batches for whose answer nobody waits, and writes down what they have cost all the same.
//
// @relation(REV-076, scope=function)
func Settle(ctx context.Context, from *store.Store, api Claude, now time.Time) error {
	batches, err := from.Abandoned(ctx)
	var problems []error
	for _, batch := range batches {
		if err := settle(ctx, from, api, batch, now); err != nil {
			problems = append(problems, fmt.Errorf("batch %s: %w", batch.ID, err))
		}
	}
	return errors.Join(append(problems, err)...)
}

func settle(ctx context.Context, from *store.Store, api Claude, batch store.Batch, now time.Time) error {
	ended, err := api.Ended(ctx, batch.ID)
	if err == nil && !ended {
		ended, err = api.Cancel(ctx, batch.ID)
	}
	var result claude.Result
	if err == nil {
		if !ended {
			return nil // next time
		}
		result, err = api.Result(ctx, batch.ID)
	}
	if err != nil && !isGone(err) {
		return err
	}
	cost, used := money.Money(0), store.Used{Model: batch.Model}
	if result.Message != nil {
		used = usedBy(batch.Model, result.Message.Usage)
		if cost, err = model.Cost(batch.Model, result.Message.Usage, true); err != nil {
			return err
		}
	}
	return from.Settle(ctx, batch, used, cost, now)
}

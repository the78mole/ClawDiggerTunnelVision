package job

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/analysers"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/review"
)

// maxLine of the coordinator in bytes. The findings and answers in it are from strangers.
const maxLine = 256 << 20

// errEnded: the coordinator has ended the connection, for example because a limit is reached. It goes on later.
var errEnded = errors.New("the coordinator has ended the connection")

// refused is the reason why the coordinator does not give something.
type refused string

func (r refused) Error() string { return string(r) }

// channel is the connection to the coordinator. Both sides write one JSON object per line.
type channel struct {
	from *bufio.Reader
	to   io.Writer
}

func (c *channel) tell(message any) error {
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	if _, err := c.to.Write(append(data, '\n')); err != nil {
		return fmt.Errorf("%w: %w", errEnded, err)
	}
	return nil
}

// ask for something and read the answer.
func (c *channel) ask(question, into any) error {
	if err := c.tell(question); err != nil {
		return err
	}
	var found struct {
		Answer json.RawMessage `json:"answer"`
		Error  *string         `json:"error"`
	}
	if err := c.read(&found); err != nil {
		return err
	}
	if found.Error != nil {
		return refused(characters.First(*found.Error, 500))
	}
	return json.Unmarshal(found.Answer, into)
}

func (c *channel) read(into any) error {
	var whole []byte
	for {
		part, err := c.from.ReadSlice('\n')
		if len(whole)+len(part) > maxLine {
			return errors.New("the coordinator sends too much at once")
		}
		whole = append(whole, part...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			return errEnded
		}
		return json.Unmarshal(whole, into)
	}
}

// plan asks whether the review may begin, and gets the texts of its language.
func (c *channel) plan(what look) (map[string]string, error) {
	var found struct {
		Texts map[string]string `json:"texts"`
	}
	err := c.ask(struct {
		Ask string `json:"ask"`
		look
	}{"plan", what}, &found)
	return found.Texts, err
}

// message sends a request to the model. guide: it is for the reviewer's guide.
func (c *channel) message(request json.RawMessage, guide bool) (*review.Answer, error) {
	found := &review.Answer{}
	err := c.ask(struct {
		Ask     string          `json:"ask"`
		Request json.RawMessage `json:"request"`
		Guide   bool            `json:"guide,omitempty"`
	}{"message", request, guide}, found)
	var no refused
	if errors.As(err, &no) {
		return nil, &review.ModelError{Text: string(no)}
	}
	return found, err
}

// list makes sure that the newest list for a tool is there. Gives the day of the last one if there is no newer one to get.
func (c *channel) list(name string) (day string, err error) {
	err = c.ask(map[string]string{"ask": "list", "name": name}, &day)
	return day, err
}

// exchange brings work for an analyser to its container. The analysers run in another one than the engine, so one of them that is
// taken over can neither change the review nor speak to the coordinator.
//
// @relation(REV-108, scope=function)
func (c *channel) exchange(_ context.Context, job []byte) ([]byte, error) {
	var found json.RawMessage
	err := c.ask(map[string]any{"ask": "check", "job": json.RawMessage(job)}, &found)
	var no refused
	if errors.As(err, &no) {
		return nil, &analysers.OutputError{Text: string(no)}
	}
	return found, err
}

func (c *channel) progress(now review.Progress) error {
	return c.tell(map[string]any{"tell": "progress", "progress": now})
}

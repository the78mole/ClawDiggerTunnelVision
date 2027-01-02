package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/desk"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/rights"
)

const maxAnswer = 64 << 20

// Desk is the way to the coordinator. The web page has no other access to anything.
type Desk struct {
	client *http.Client
	mutex  sync.Mutex
	state  string
	asked  time.Time
}

// NewDesk behind a Unix socket.
func NewDesk(socket string) *Desk {
	return &Desk{client: &http.Client{Timeout: 5 * time.Minute, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}}
}

// errMissing means that there is no such page.
var errMissing = errors.New("this does not exist")

// refusal of the coordinator, for the person who has asked.
type refusal struct {
	status int
	text   string
}

func (r *refusal) Error() string { return r.text }

func (d *Desk) ask(ctx context.Context, method, path string, question, answer any) error {
	var body io.Reader
	if question != nil {
		data, err := json.Marshal(question)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, "http://desk"+path, body)
	if err != nil {
		return err
	}
	response, err := d.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxAnswer))
	if err != nil {
		return err
	}
	if response.StatusCode == http.StatusNotFound {
		return errMissing
	}
	if response.StatusCode != http.StatusOK {
		var refused struct{ Error string }
		if json.Unmarshal(data, &refused) != nil || refused.Error == "" ||
			response.StatusCode >= http.StatusInternalServerError && response.StatusCode != http.StatusBadGateway { // that is an order that has failed
			return fmt.Errorf("the coordinator answers %d: %.200s", response.StatusCode, data)
		}
		return &refusal{response.StatusCode, refused.Error}
	}
	return json.Unmarshal(data, answer)
}

func read[T any](ctx context.Context, d *Desk, path string) (*T, error) {
	found := new(T)
	return found, d.ask(ctx, http.MethodGet, path, nil, found)
}

type person struct {
	Name   string `json:"name"`
	Number int64  `json:"number"`
}

// order something in the name of a person.
func (d *Desk) order(ctx context.Context, who rights.Creator, what desk.Order) error {
	var answer struct{}
	return d.ask(ctx, http.MethodPost, "/v1/orders", struct {
		Person person `json:"person"`
		desk.Order
	}{person(who), what}, &answer)
}

// State differs once something may have changed. Many open pages ask, and only one question a second goes on.
//
// @relation(REV-092, scope=function)
func (d *Desk) State(ctx context.Context) string {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	if time.Since(d.asked) < look {
		return d.state
	}
	var answer struct{ State string }
	within, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := d.ask(within, http.MethodGet, "/v1/state", nil, &answer); err == nil {
		d.state = answer.State
	}
	d.asked = time.Now()
	return d.state
}

func inPath(parts ...string) string {
	path := ""
	for _, one := range parts {
		path += "/" + url.PathEscape(one)
	}
	return path
}

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"time"
)

const (
	checkTime = 15 * time.Minute // longer than the container gives a job
	maxRows   = 64 << 20
)

// Checkers is the socket of the container with the analysers. The engine reads what they find, and nothing here does.
type Checkers string

// Check lets one analyser work.
func (c Checkers) Check(ctx context.Context, check Check) (json.RawMessage, error) {
	within, cancel := context.WithTimeout(ctx, checkTime)
	defer cancel()
	answer, err := c.ask(within, check)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, Refused("the container with the checkers does not answer: " + short(err.Error()))
	}
	return answer, nil
}

func (c Checkers) ask(ctx context.Context, check Check) (json.RawMessage, error) {
	request, err := json.Marshal(check)
	if err != nil {
		return nil, err
	}
	connection, err := (&net.Dialer{}).DialContext(ctx, "unix", string(c))
	if err != nil {
		return nil, err
	}
	defer connection.Close()
	defer context.AfterFunc(ctx, func() { _ = connection.Close() })()
	if _, err := connection.Write(request); err != nil {
		return nil, err
	}
	if half, ok := connection.(*net.UnixConn); ok {
		if err := half.CloseWrite(); err != nil {
			return nil, err
		}
	}
	answer, err := io.ReadAll(io.LimitReader(connection, maxRows+1))
	if err != nil {
		return nil, err
	}
	if len(answer) > maxRows || !isObject(answer) {
		return nil, errors.New("an unreadable answer")
	}
	return answer, nil
}

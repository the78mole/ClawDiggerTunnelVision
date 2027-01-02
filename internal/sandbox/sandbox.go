// Package sandbox runs the analysers and the reviews, one job at a time, and leaves nothing of a job behind.
//
// Both read files of strangers, so one of them could take the program over. The container has no network and no keys,
// but without this package such a process could stay, and read or change what later jobs bring from other repositories.
// So this program is the first process of the container: after every job it ends all others and empties all
// folders that can be written. If that does not work, it ends itself, and with it the container.
//
// @relation(REV-019, REV-108, scope=file)
package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"time"
)

// Runner does jobs. The fields are limits and places, all are needed.
type Runner struct {
	Command    []string      // reads a job from its input and writes the answer as JSON
	Timeout    time.Duration // for the whole job
	Patience   time.Duration // for the service to send a job or to take the answer
	MaxRequest int64         // bytes
	MaxAnswer  int64         // bytes
	Clean      func() error  // leaves nothing of the job
	// Stream gives the connection to the command as its input and output. So it can ask for more, and the other side sets
	// the limits for sizes. The end of the connection says that everything is clean.
	Stream bool
}

// Serve takes one connection after the other. It only returns with an error, after which the container must end.
func (r Runner) Serve(ctx context.Context, listener net.Listener) error {
	// Something may be left from before, for example if only this program was started again.
	if err := r.Clean(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	for {
		connection, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		job := r.one
		if r.Stream {
			job = r.stream
		}
		if err := job(ctx, connection); err != nil {
			return err
		}
	}
}

// one gives an error only if the container is not clean afterwards.
func (r Runner) one(ctx context.Context, connection net.Conn) error {
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(r.Patience))
	request, err := read(connection, r.MaxRequest)
	if err != nil {
		slog.Warn("no usable job", "error", err)
		r.answer(connection, failure(err))
		return nil
	}
	answer := r.run(ctx, request)
	// First clean, then answer: whoever has the answer can rely on it.
	if err := r.Clean(); err != nil {
		return fmt.Errorf("something of a job is left: %w", err)
	}
	r.answer(connection, answer)
	return nil
}

// stream ends the connection only once everything of the job is gone.
//
// @relation(REV-903, scope=function)
func (r Runner) stream(ctx context.Context, connection net.Conn) error {
	defer connection.Close()
	unix, ok := connection.(*net.UnixConn)
	if !ok {
		return errors.New("a job needs a Unix socket")
	}
	file, err := unix.File()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()
	watched := make(chan struct{})
	go func() { // a hostile job could ignore that the other side has gone, and keep the place for others
		defer close(watched)
		if err := hungUp(ctx, int(file.Fd())); err != nil {
			slog.Error("cannot watch the connection of a job", "error", err)
		}
		cancel()
	}()
	command := exec.CommandContext(ctx, r.Command[0], r.Command[1:]...)
	command.Stdin, command.Stdout, command.Stderr = file, file, os.Stderr
	err = command.Run()
	cancel()
	<-watched
	_ = file.Close()
	if err != nil { // the other side notices that the last message is missing
		slog.Warn("a job has not finished", "error", err)
	}
	if err := r.Clean(); err != nil {
		return fmt.Errorf("something of a job is left: %w", err)
	}
	return nil
}

func (r Runner) answer(connection net.Conn, answer []byte) {
	_ = connection.SetDeadline(time.Now().Add(r.Patience))
	if _, err := connection.Write(answer); err != nil {
		slog.Warn("the service did not take the answer", "error", err)
	}
}

func (r Runner) run(ctx context.Context, request []byte) []byte {
	ctx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()
	command := exec.CommandContext(ctx, r.Command[0], r.Command[1:]...)
	command.Stdin = bytes.NewReader(request)
	output := &limited{left: r.MaxAnswer, full: cancel}
	command.Stdout = output
	command.Stderr = os.Stderr
	command.WaitDelay = time.Second // a process that stays behind could keep the output open
	err := command.Run()
	switch {
	case output.left < 0:
		return failure(errors.New("the answer is too long"))
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return failure(fmt.Errorf("stopped after %s", r.Timeout))
	case err != nil && !errors.Is(err, exec.ErrWaitDelay):
		return failure(err)
	case !json.Valid(output.data.Bytes()):
		return failure(errors.New("the analyser gave no usable answer"))
	}
	return output.data.Bytes()
}

func failure(err error) []byte {
	text, _ := json.Marshal(map[string]string{"error": err.Error()})
	return text
}

func read(from io.Reader, most int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(from, most+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > most {
		return nil, errors.New("the message is too long")
	}
	return data, nil
}

// limited keeps the output up to a size, and ends the job after that.
type limited struct {
	data bytes.Buffer
	left int64
	full func()
}

func (l *limited) Write(part []byte) (int, error) {
	if l.left -= int64(len(part)); l.left < 0 {
		l.full()
		return 0, errors.New("too long")
	}
	return l.data.Write(part)
}

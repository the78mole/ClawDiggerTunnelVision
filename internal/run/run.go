// Package run has what all programs need: a log, an orderly end, and careful limits for servers.
package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"sync"
	"syscall"
	"time"
)

// Main calls work until it ends or the container is stopped, and ends the program with 1 after an error.
func Main(work func(context.Context) error) { start(os.Stdout, work) }

// MainQuiet is the same for programs whose output others read. The log goes to the error output.
func MainQuiet(work func(context.Context) error) { start(os.Stderr, work) }

func start(log io.Writer, work func(context.Context) error) {
	slog.SetDefault(newLog(log))
	stop, done := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	err := work(stop)
	done()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// newLog writes one line per entry. Line breaks inside of values are escaped, so that no text from outside can look
// like an entry of its own.
func newLog(to io.Writer) *slog.Logger { return slog.New(slog.NewTextHandler(to, nil)) }

// Safely does a piece of work of a part of the program. A bug in it becomes an error, so that everything else goes on. about are
// further values for the log.
func Safely(part string, work func() error, about ...any) (err error) {
	defer func() {
		if problem := recover(); problem != nil {
			slog.Error("a bug", append([]any{"part", part, "problem", problem, "stack", string(debug.Stack())}, about...)...)
			err = fmt.Errorf("a bug in the %s, the log of the service says where", part)
		}
	}()
	return work()
}

// Serve answers requests until the context ends, and then gives those that run some seconds.
func Serve(ctx context.Context, listener net.Listener, server *http.Server) error {
	server.ReadHeaderTimeout = 5 * time.Second
	server.IdleTimeout = 30 * time.Second
	server.MaxHeaderBytes = 16 << 10
	server.ErrorLog = slog.NewLogLogger(slog.Default().Handler(), slog.LevelWarn)
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	slog.Info("started", "address", listener.Addr().String())
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	patience, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(patience); errors.Is(err, context.DeadlineExceeded) {
		return server.Close()
	} else if err != nil {
		return err
	}
	return nil
}

// ListenPrivate listens on a Unix socket that only the same user can use. It replaces the socket of an earlier run.
func ListenPrivate(path string) (net.Listener, error) {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	before := syscall.Umask(0o177) // counts from the first moment, unlike a later chmod
	defer syscall.Umask(before)
	return net.Listen("unix", path)
}

// Limit how many connections a listener has at the same time. Others wait.
func Limit(listener net.Listener, most int) net.Listener {
	return &limited{Listener: listener, free: make(chan struct{}, most), closed: make(chan struct{})}
}

type limited struct {
	net.Listener
	free   chan struct{}
	closed chan struct{}
	once   sync.Once
}

func (l *limited) Accept() (net.Conn, error) {
	select {
	case l.free <- struct{}{}:
	case <-l.closed:
		return nil, net.ErrClosed
	}
	connection, err := l.Listener.Accept()
	if err != nil {
		<-l.free
		return nil, err
	}
	return &counted{Conn: connection, end: func() { <-l.free }}, nil
}

func (l *limited) Close() error {
	l.once.Do(func() { close(l.closed) })
	return l.Listener.Close()
}

type counted struct {
	net.Conn
	once sync.Once
	end  func()
}

func (c *counted) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.end)
	return err
}

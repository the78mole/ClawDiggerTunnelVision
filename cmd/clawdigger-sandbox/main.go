// Command clawdigger-sandbox is the first process of the containers for the analysers and the reviews.
package main

import (
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/run"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/sandbox"
)

func main() {
	socket := flag.String("socket", "/run/clawdigger/checkers.sock", "Unix socket for the service")
	stream := flag.Bool("stream", false, "give the whole connection to the command")
	timeout := flag.Duration("timeout", 12*time.Minute, "for a whole job")
	flag.Parse()
	run.Main(func(ctx context.Context) error {
		if flag.NArg() == 0 {
			return errors.New("the command for a job is missing")
		}
		if os.Getpid() != 1 {
			return errors.New("this program only works as the first process of a container, without init")
		}
		if err := sandbox.Protect(); err != nil {
			return err
		}
		// The folder of the socket outlives the container, with whatever an earlier job has done to it.
		if err := sandbox.Restore(filepath.Dir(*socket)); err != nil {
			return err
		}
		listener, err := run.ListenPrivate(*socket)
		if err != nil {
			return err
		}
		// /dev/shm and /dev/mqueue are writable in every container.
		container := &sandbox.Container{Folders: []string{"/tmp", "/dev/shm", "/dev/mqueue"}, Socket: *socket}
		if err := container.Remember(); err != nil {
			return err
		}
		return sandbox.Runner{
			Command: flag.Args(), Stream: *stream, Timeout: *timeout, Patience: time.Minute,
			MaxRequest: 200_000_000, MaxAnswer: 64 << 20, Clean: container.Clean,
		}.Serve(ctx, listener)
	})
}

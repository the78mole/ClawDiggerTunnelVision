// Command clawdigger-setup creates the GitHub App of an installation. deploy/install.sh starts it. It writes the key
// into a file, and the ID and the short name of the app to its output.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/github"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/run"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/setup"
)

func main() {
	address := flag.String("address", "127.0.0.1:8090", "address and port to listen on")
	self := flag.String("self", "http://127.0.0.1:8090", "address of the form in the browser")
	url := flag.String("url", "https://github.com", "address of GitHub")
	owner := flag.String("owner", "", "account to which the app will belong")
	closes := flag.Bool("close", false, "the app may also close its conversations, for which it needs to write code")
	public := flag.Bool("public", false, "other accounts can install the app, too")
	key := flag.String("key-file", "/secrets/github-app.pem", "file for the private key")
	wait := flag.Duration("wait", time.Hour, "how long to wait for the person") // the code of GitHub holds as long
	flag.Parse()
	run.MainQuiet(func(ctx context.Context) error {
		ctx, cancel := context.WithTimeoutCause(ctx, *wait, errors.New("nobody has created the app in time"))
		defer cancel()
		form, err := setup.New(ctx, *url, github.API(*url), *owner, *self, *closes, *public)
		if err != nil {
			return err
		}
		listener, err := net.Listen("tcp", *address)
		if err != nil {
			return err
		}
		serving, stop := context.WithCancel(ctx)
		defer stop()
		ended := make(chan error, 1)
		go func() {
			ended <- run.Serve(serving, listener, &http.Server{Handler: form.Handler(), ReadTimeout: 10 * time.Second, WriteTimeout: time.Minute})
		}()
		select {
		case err := <-ended:
			return err
		case <-ctx.Done():
			return context.Cause(ctx)
		case app := <-form.Done():
			// First the key, because GitHub gives it only once.
			if err := write(*key, app.Key); err != nil {
				return err
			}
			fmt.Println(app.ID, app.Slug)
			stop() // the browser still gets its answer
			return <-ended
		}
	})
}

// write replaces an earlier key, and never leaves half of one.
func write(path, text string) error {
	next := path + ".new"
	_ = os.Remove(next)
	file, err := os.OpenFile(next, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o400)
	if err != nil {
		return err
	}
	_, err = file.WriteString(text)
	if err = errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Rename(next, path)
}

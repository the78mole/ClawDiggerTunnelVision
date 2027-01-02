// Command clawdigger-webhook receives the webhooks of GitHub behind a reverse proxy with HTTPS.
package main

import (
	"context"
	"flag"
	"net"
	"net/http"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/run"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/secret"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/wake"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/webhook"
)

func main() {
	address := flag.String("address", "127.0.0.1:8081", "address and port")
	file := flag.String("secret-file", "/run/secrets/webhook-secret", "file with the secret of the webhook")
	folder := flag.String("wake", "/wake", "folder for the notes to the service")
	flag.Parse()
	run.Main(func(ctx context.Context) error {
		key, err := secret.Read(*file)
		if err != nil {
			return err
		}
		handler, err := webhook.Handler(key, wake.Folder(*folder))
		if err != nil {
			return err
		}
		listener, err := net.Listen("tcp", *address)
		if err != nil {
			return err
		}
		// GitHub does not wait longer than 10 seconds either.
		return run.Serve(ctx, listener, &http.Server{Handler: handler, ReadTimeout: 10 * time.Second, WriteTimeout: 20 * time.Second})
	})
}

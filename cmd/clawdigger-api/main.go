// Command clawdigger-api answers programs (REST) and language models (MCP) that have an access token.
package main

import (
	"context"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/api"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/run"
)

const connections = 50

func main() {
	file := flag.String("config", "/etc/clawdigger/clawdigger.yml", "settings file")
	address, port := flag.String("address", "127.0.0.1", "IP address to listen on"), flag.Int("port", 8082, "port to listen on")
	swagger := flag.String("swagger", "/opt/swagger-ui", "folder with Swagger UI, for the page that tries the API out")
	flag.Parse()
	run.Main(func(ctx context.Context) error {
		settings, err := config.Load(*file)
		if err != nil {
			return err
		}
		handler, err := api.New(settings, *swagger, time.Now)
		if err != nil {
			return err
		}
		listener, err := net.Listen("tcp", net.JoinHostPort(*address, strconv.Itoa(*port)))
		if err != nil {
			return err
		}
		slog.Info("the API works", "address", *address, "port", *port)
		return run.Serve(ctx, run.Limit(listener, connections), &http.Server{Handler: handler, ReadTimeout: 20 * time.Second})
	})
}

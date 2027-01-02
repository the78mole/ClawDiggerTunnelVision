// Command clawdigger-web is the web page. With the command "password", it asks for a password and prints the hash for
// web.sign_in.password in the settings.
//
// @relation(DEL-002, scope=file)
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // the image has no list of time zones

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/run"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/web"
)

// Every open page holds a connection.
const connections = 200

// @relation(REV-117, scope=function)
func main() {
	file := flag.String("config", "/etc/clawdigger/clawdigger.yml", "settings file")
	address, port := flag.String("address", "127.0.0.1", "IP address to listen on"), flag.Int("port", 8080, "port to listen on")
	flag.Parse()
	if flag.Arg(0) == "password" {
		run.MainQuiet(func(context.Context) error { return password(os.Stdin, os.Stdout) })
		return
	}
	run.Main(func(ctx context.Context) error {
		settings, err := config.Load(*file)
		if err != nil {
			return err
		}
		client := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		handler, err := web.New(settings, client, time.Now)
		if err != nil {
			return err
		}
		listener, err := net.Listen("tcp", net.JoinHostPort(*address, strconv.Itoa(*port)))
		if err != nil {
			return err
		}
		slog.Info("the web page works", "address", *address, "port", *port)
		return run.Serve(ctx, run.Limit(listener, connections), &http.Server{Handler: handler, ReadTimeout: 20 * time.Second})
	})
}

// password from the input. It is shown while somebody types it, because this program only needs it once.
//
// @relation(REV-057, scope=function)
func password(in io.Reader, out io.Writer) error {
	lines := bufio.NewScanner(in)
	ask := func(text string) string {
		fmt.Fprint(os.Stderr, text)
		lines.Scan()
		return strings.TrimRight(lines.Text(), "\r")
	}
	first := ask(fmt.Sprintf("New password, at least %d characters: ", web.MinPassword))
	if ask("Once more: ") != first {
		return errors.New("the two passwords are different")
	}
	hash, err := web.HashOf(first)
	if err == nil {
		_, err = fmt.Fprintln(out, hash)
	}
	return err
}

package broker

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/control"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/repository"
)

// Asking is for an installation whose coordinator knows where the service is active.
//
// @relation(REV-904, scope=class)
type Asking struct{ client *http.Client }

// NewAsking uses the socket of the coordinator.
func NewAsking(socket string) Asking {
	return Asking{&http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}}
}

// Access of the service to a repository. Without a clear answer, there is none.
func (a Asking) Access(name string) control.Access {
	if !repository.Valid(name) {
		return control.None
	}
	answer, err := a.client.Get("http://coordinator/v1/access/" + strings.ToLower(name))
	if err != nil {
		slog.Error("the coordinator does not say where the service is active", "error", err)
		return control.None
	}
	defer answer.Body.Close()
	var found struct{ Access control.Access }
	if err := json.NewDecoder(io.LimitReader(answer.Body, 1000)).Decode(&found); err != nil || answer.StatusCode != http.StatusOK {
		slog.Error("the coordinator does not say where the service is active", "status", answer.StatusCode, "error", err)
		return control.None
	}
	return found.Access
}

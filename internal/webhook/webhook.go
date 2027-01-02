// Package webhook receives the webhooks of GitHub. It is the only part that the internet can reach, so it knows
// nothing but the secret of the webhook, and only leaves the name of a repository for the service.
//
// @relation(REV-002, REV-019, REV-123, scope=file)
package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/repository"
)

const (
	// Path is the only address that exists.
	Path = "/webhook"
	// MaxBody in bytes. GitHub sends up to 25 MB, but these events only contain a few texts of at most 65,536 characters.
	MaxBody = 5 << 20
	// MinSecret is the shortest secret in characters. With an empty one, everybody could sign.
	MinSecret = 32
	// parallel bodies are in memory at the same time.
	parallel = 8
)

// What can give the service something to do. All other events and actions are ignored.
var actions = map[string][]string{
	"pull_request":               {"opened", "reopened", "closed", "synchronize", "edited", "ready_for_review", "converted_to_draft"},
	"issue_comment":              {"created"},
	"pull_request_review_thread": {"resolved", "unresolved"},
}

// Notes takes the names of repositories at which the service should look.
type Notes interface{ Name(repository string) error }

type receiver struct {
	secret   []byte
	notes    Notes
	turns    chan struct{}
	patience time.Duration // how long a request waits for its turn
}

// Handler answers the webhooks that are signed with the secret.
func Handler(secret string, notes Notes) (http.Handler, error) {
	if len(secret) < MinSecret {
		return nil, fmt.Errorf("the secret of the webhook needs at least %d characters", MinSecret)
	}
	return &receiver{[]byte(secret), notes, make(chan struct{}, parallel), 5 * time.Second}, nil
}

func (r *receiver) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	status, text := r.receive(w, request)
	if text == "" {
		text = http.StatusText(status)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, text) // GitHub shows it at the delivery
}

func (r *receiver) receive(w http.ResponseWriter, request *http.Request) (int, string) {
	if request.URL.RequestURI() != Path {
		return http.StatusNotFound, ""
	}
	if request.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		return http.StatusMethodNotAllowed, ""
	}
	// Everything that is cheap to check comes before the body is read.
	signature, ok := parse(request.Header.Get("X-Hub-Signature-256"))
	if !ok {
		slog.Warn("webhook refused: no usable signature")
		return http.StatusUnauthorized, ""
	}
	if request.ContentLength < 0 {
		return http.StatusLengthRequired, ""
	}
	if request.ContentLength > MaxBody {
		slog.Warn("webhook refused: too large", "bytes", request.ContentLength)
		return http.StatusRequestEntityTooLarge, ""
	}
	turn := time.NewTimer(r.patience)
	defer turn.Stop()
	select {
	case r.turns <- struct{}{}:
		defer func() { <-r.turns }()
	case <-turn.C:
		slog.Warn("webhook refused: too many at once")
		return http.StatusServiceUnavailable, ""
	case <-request.Context().Done():
		return http.StatusServiceUnavailable, ""
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, request.Body, MaxBody))
	if err != nil {
		if tooLarge := (*http.MaxBytesError)(nil); errors.As(err, &tooLarge) {
			return http.StatusRequestEntityTooLarge, ""
		}
		return http.StatusBadRequest, ""
	}
	if !signed(r.secret, body, signature) {
		slog.Warn("webhook refused: wrong signature")
		return http.StatusUnauthorized, ""
	}
	name := repositoryOf(request.Header.Get("X-GitHub-Event"), body)
	if name == "" {
		return http.StatusOK, "nothing to do"
	}
	if err := r.notes.Name(name); err != nil {
		slog.Error("no note for the service", "repository", name, "error", err)
		return http.StatusInternalServerError, ""
	}
	slog.Info("named by a webhook", "repository", name)
	return http.StatusAccepted, "the service looks at it"
}

// parse reads the header of GitHub, "sha256=" and 64 hexadecimal digits.
func parse(header string) ([]byte, bool) {
	digits, found := strings.CutPrefix(header, "sha256=")
	if !found || len(digits) != 2*sha256.Size {
		return nil, false
	}
	signature, err := hex.DecodeString(digits)
	return signature, err == nil
}

// signed compares in constant time. https://docs.github.com/webhooks/using-webhooks/validating-webhook-deliveries
func signed(secret, body, signature []byte) bool {
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return hmac.Equal(mac.Sum(nil), signature)
}

// repositoryOf gives the repository at which the service should look, or nothing if there is no reason to.
func repositoryOf(event string, body []byte) string {
	var data struct {
		Action     string
		Repository struct {
			FullName string `json:"full_name"`
		}
		Issue struct {
			PullRequest map[string]any `json:"pull_request"`
		}
		Sender struct{ Type string }
	}
	if json.Unmarshal(body, &data) != nil || !slices.Contains(actions[event], data.Action) {
		return ""
	}
	// Comments of issues contain no commands, and those of bots are often from this service itself.
	if event == "issue_comment" && (len(data.Issue.PullRequest) == 0 || data.Sender.Type == "Bot") {
		return ""
	}
	if !repository.Valid(data.Repository.FullName) {
		return ""
	}
	return data.Repository.FullName
}

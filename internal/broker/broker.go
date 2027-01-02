// Package broker keeps the key of the GitHub App and the key for Claude, so that no process that reads content of
// strangers has them. The service asks it over a Unix socket.
//
// It gives tokens for single repositories with one of a few fixed sets of rights, and passes requests on to Claude.
// It does not replace the checks of the service: who controls the service can use what is offered here, but cannot
// take a key away, reach other repositories or get other rights.
//
// @relation(REV-019, scope=file)
package broker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/control"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/github"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/repository"
)

const maxQuestion = 4 << 10

// What tokens may do, by their purpose. A token never gets more, even if the app has more rights.
var purposes = map[string]github.Permissions{
	github.Reading: {"contents": "read", "metadata": "read", "pull_requests": "read"},
	// Only for the few requests that write comments.
	github.Commenting: {"metadata": "read", "pull_requests": "write"},
	// GitHub closes conversations only for those who may write code. Also to propose the settings file of a repository.
	github.Closing:       {"contents": "write", "metadata": "read", "pull_requests": "write"},
	github.WritingIssues: {"issues": "write", "metadata": "read"},
	// For a reaction in a pull request, if "comment" is not enough. GitHub only documents "issues" for it, but refuses
	// that alone there.
	github.Reacting:        {"issues": "write", "metadata": "read", "pull_requests": "write"},
	github.Checking:        {"checks": "write", "metadata": "read"},
	github.ReadingChecks:   {"checks": "read", "metadata": "read"},
	github.ReadingStatuses: {"metadata": "read", "statuses": "read"},
}

// Rights that the app needs for all purposes. Only with closes, it may also close conversations. github.Advising is not part
// of them: GitHub does not document the name of its right, but tells it once somebody has given it to the app.
func Rights(closes bool) github.Permissions {
	all := github.Permissions{}
	for purpose, rights := range purposes {
		if purpose == github.Closing && !closes {
			continue
		}
		for right, level := range rights {
			if all[right] != "write" {
				all[right] = level
			}
		}
	}
	return all
}

// What is still possible while the service finishes its work in a repository that was deactivated.
var whileEnding = map[string]bool{github.Reading: true, github.Checking: true}

// Repositories knows where the service is active.
type Repositories interface {
	Access(name string) control.Access
}

type broker struct {
	app    *github.App
	active Repositories
}

// Handler answers the service.
func Handler(app *github.App, active Repositories, claude http.Handler) http.Handler {
	b := &broker{app, active}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/token", b.token)
	mux.HandleFunc("GET /v1/app", b.name)
	mux.HandleFunc("GET /v1/repositories", b.repositories)
	mux.Handle(ClaudePath+"/", http.StripPrefix(ClaudePath, claude))
	return mux
}

func (b *broker) token(w http.ResponseWriter, r *http.Request) {
	var question struct {
		Repository, Purpose string
		Fresh               bool // a person is asking, who may have changed the rights
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxQuestion))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&question); err != nil {
		refuse(w, http.StatusBadRequest, "the question is not readable")
		return
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		refuse(w, http.StatusBadRequest, "the question is not readable")
		return
	}
	if !repository.Valid(question.Repository) {
		refuse(w, http.StatusBadRequest, "no name of a repository")
		return
	}
	rights, known := purposes[question.Purpose]
	if !known && question.Purpose != github.Advising {
		refuse(w, http.StatusBadRequest, "unknown purpose")
		return
	}
	access := b.active.Access(question.Repository)
	if access != control.Full && !(access == control.Ending && whileEnding[question.Purpose]) {
		slog.Warn("token refused, the repository is not active", "repository", question.Repository, "purpose", question.Purpose)
		refuse(w, http.StatusForbidden, "the repository is not active")
		return
	}
	if question.Purpose == github.Advising {
		var err error
		if rights, err = b.advising(r.Context(), question.Repository); err != nil {
			answer(w, nil, err)
			return
		}
	}
	if question.Fresh {
		b.app.Forget(question.Repository)
	}
	token, isNew, err := b.app.Token(r.Context(), question.Repository, rights)
	if err != nil {
		answer(w, nil, err)
		return
	}
	if isNew {
		slog.Info("new token", "repository", question.Repository, "purpose", question.Purpose)
	}
	answer(w, map[string]string{"token": token.Secret, "expires_at": token.Until.UTC().Format(time.RFC3339)}, nil)
}

func (b *broker) advising(ctx context.Context, name string) (github.Permissions, error) {
	granted, err := b.app.Granted(ctx, name)
	if err != nil {
		return nil, err
	}
	for right, level := range granted {
		if strings.HasSuffix(right, "advisories") && level == "write" {
			return github.Permissions{"metadata": "read", right: "write"}, nil
		}
	}
	return nil, &github.Error{Status: http.StatusForbidden,
		Text: `the GitHub App has no permission "Repository security advisories: Read and write" in ` + name}
}

func (b *broker) name(w http.ResponseWriter, r *http.Request) {
	name, err := b.app.Name(r.Context())
	answer(w, map[string]string{"name": name}, err)
}

func (b *broker) repositories(w http.ResponseWriter, r *http.Request) {
	found, err := b.app.Repositories(r.Context())
	branches, numbers := map[string]string{}, map[string]int64{}
	for name, one := range found.Repositories {
		branches[name], numbers[name] = one.Branch, one.Number
	}
	answer(w, map[string]any{"repositories": branches, "numbers": numbers, "failed": found.Failed, "others": found.Others}, err)
}

// answer gives an error of GitHub with its status, so that the service can tell what helps.
func answer(w http.ResponseWriter, found any, err error) {
	if err == nil {
		write(w, http.StatusOK, found)
		return
	}
	status, text := 0, "the broker failed, see its log"
	if of := (*github.Error)(nil); errors.As(err, &of) {
		status, text = of.Status, of.Text
	}
	if before := (*github.Repeated)(nil); !errors.As(err, &before) {
		slog.Error("no answer for the service", "error", err)
	}
	write(w, http.StatusBadGateway, map[string]any{"error": text, "status": status})
}

func refuse(w http.ResponseWriter, status int, text string) {
	write(w, status, map[string]any{"error": text, "status": status})
}

func write(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

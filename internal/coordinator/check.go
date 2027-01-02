package coordinator

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/claude"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/github"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
)

// Keyring is what Check asks the broker for.
type Keyring interface {
	Token(ctx context.Context, repository, purpose string) (string, error)
	Name(ctx context.Context) (string, error)
	Repositories(ctx context.Context) (platform.Listing, error)
}

// needs of the service, and which permission of the GitHub App each has.
var needs = []struct {
	purpose, what, permission string
	isNeeded                  bool // by every review
}{
	{github.Reading, "read code and pull requests", "Contents: Read-only, Pull requests: Read and write", true},
	{github.Commenting, "write reviews", "Pull requests: Read and write", true},
	{github.WritingIssues, "react to commands, results of whole repositories", "Issues: Read and write", false},
	{github.Checking, "show the state of a review", "Checks: Read and write", false},
	{github.ReadingStatuses, "read older results of CI, only needed for approvals in private repositories", "Commit statuses: Read-only", false},
}

// ErrCheck says that something does not work. Everything else stands in the output already.
var ErrCheck = errors.New("something does not work yet, see above")

// CanRead is nil if the GitHub App reaches all repositories of the settings.
func CanRead(ctx context.Context, settings config.Settings, keys Keyring) error {
	for _, name := range settings.Repositories {
		if _, err := keys.Token(ctx, name, github.Reading); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

// Containers says which of the containers that read files of strangers do not answer. Without the one for the analysers, reviews
// go on and only note it, so somebody has to be told.
func Containers(ctx context.Context, settings config.Settings) (silent []string) {
	for name, socket := range containers(settings) {
		within, cancel := context.WithTimeout(ctx, 10*time.Second)
		connection, err := (&net.Dialer{}).DialContext(within, "unix", socket)
		cancel()
		if err != nil {
			slog.Error("a container does not answer", "container", name, "error", err)
			silent = append(silent, name)
			continue
		}
		_ = connection.Close()
	}
	slices.Sort(silent)
	return silent
}

func containers(settings config.Settings) map[string]string {
	all := map[string]string{"checkers": Checkers(settings)}
	for i, socket := range Engines(settings) {
		all[fmt.Sprintf("engine-%d", i+1)] = socket
	}
	return all
}

// Check tells a person whether the keys and the permissions are right, and what to do. It costs nothing.
func Check(ctx context.Context, settings config.Settings, keys Keyring, model *claude.Client, out io.Writer) error {
	say := func(format string, values ...any) { _, _ = fmt.Fprintf(out, format+"\n", values...) }
	name, err := keys.Name(ctx)
	if err != nil {
		say("FAILED:   GitHub App: %v. Do ID and key fit together? Otherwise: deploy/install.sh app", err)
		return ErrCheck
	}
	say("ok:       GitHub App %s", name)
	var notInstalled, lacks, fails, noModel bool
	for _, repository := range settings.Repositories {
	purposes:
		for _, one := range needs {
			if one.purpose == github.Commenting && !slices.Contains(settings.Publish, repository) {
				continue
			}
			_, err := keys.Token(ctx, repository, one.purpose)
			var refused *github.Error
			status := 0
			if errors.As(err, &refused) {
				status = refused.Status
			}
			switch {
			case err == nil:
				say("ok:       %s: %s", repository, one.what)
				continue
			case status == http.StatusUnprocessableEntity:
				word := "optional:"
				if lacks = true; one.isNeeded {
					word, fails = "FAILED:  ", true
				}
				say("%s %s: cannot %s, needs %s", word, repository, one.what, one.permission)
				continue
			case status == http.StatusNotFound:
				say("FAILED:   %s: the app is not installed there, or the name is wrong", repository)
				notInstalled = true
			default:
				say("FAILED:   %s, %s: %v", repository, one.what, err)
			}
			fails = true
			break purposes // the others would say the same
		}
	}
	// There is no such batch. Only with a valid key, Claude says so.
	var refused *claude.Error
	if _, err := model.Ended(ctx, "msgbatch_check"); err == nil || errors.As(err, &refused) && (refused.Status == http.StatusNotFound || refused.Status == http.StatusBadRequest) {
		say("ok:       API key for Claude")
	} else {
		say("FAILED:   API key for Claude: %v", err)
		noModel, fails = true, true
	}
	if found, err := keys.Repositories(ctx); err != nil {
		say("note:     it is not known where else the app is installed: %v", err)
	} else {
		more := 0
		reached := map[string]bool{}
		for _, one := range found.Found {
			owner, _, _ := strings.Cut(strings.ToLower(one.Name), "/")
			reached[owner] = true
			if !slices.ContainsFunc(settings.Repositories, func(name string) bool { return strings.EqualFold(name, one.Name) }) {
				more++
			}
		}
		if more > 0 {
			say("note:     the app can also reach %d other repositories. Better choose \"Only select repositories\": %s/settings/installations", more, settings.URL)
		}
		if len(found.Failed) > 0 {
			say("note:     GitHub gave no complete answer about these accounts, see the log of the broker: %s", strings.Join(found.Failed, ", "))
		}
		if len(found.Others) > 0 {
			say("note:     these accounts have installed the app, but are left out: %s. To allow them: deploy/install.sh accounts, or github.accounts in clawdigger.yml", strings.Join(found.Others, ", "))
		}
		for _, account := range settings.Accounts {
			if !reached[account] && !slices.ContainsFunc(found.Failed, func(one string) bool { return strings.EqualFold(one, account) }) {
				say("note:     the app reaches no repository of %s. Install it there. For accounts other than its owner, first make it public, under \"Advanced\" in its settings", account)
				notInstalled = true
			}
		}
	}
	if silent := Containers(ctx, settings); len(silent) > 0 {
		say("FAILED:   these containers do not answer: %s. See: docker compose logs %s", strings.Join(silent, ", "), strings.Join(silent, " "))
		fails = true
	} else {
		say("ok:       containers for reviews and static analysers")
	}
	slug := strings.TrimSuffix(name, "[bot]")
	if lacks {
		say("\nPermissions are set at %s/settings/apps/%s/permissions\nand then have to be accepted at %s/settings/installations", settings.URL, slug, settings.URL)
	}
	if notInstalled {
		say("\nInstall the app: %s/apps/%s/installations/new", settings.URL, slug)
	}
	if noModel {
		say("\nAnother API key: deploy/install.sh keys")
	}
	if fails {
		return ErrCheck
	}
	return nil
}

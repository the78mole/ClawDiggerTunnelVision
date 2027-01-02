// Command clawdigger-coordinator is the service. Without a command it runs until the container is stopped. The others help a
// person in the same container:
//
//	status [-healthy]                          limits and the newest jobs, or only whether the service is alive
//	show JOB                                   the review of a job
//	review [-deep] [-force] OWNER/NAME#NUMBER  order a review
//	publish JOB                                write the result of a job again
//	check [-quiet]                             whether the keys and the permissions are right, costs nothing
//	version                                    which release this is
//
// @relation(DEL-002, scope=file)
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/coordinator"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/keys"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/life"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/order"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/publish"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/rights"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/run"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/version"
)

func main() {
	file := flag.String("config", "/etc/clawdigger/clawdigger.yml", "settings file")
	flag.Parse()
	if flag.Arg(0) == "version" {
		fmt.Println("clawdigger", version.Number)
		return
	}
	if flag.NArg() == 0 {
		run.Main(func(ctx context.Context) error { return serve(ctx, *file) })
		return
	}
	run.MainQuiet(func(ctx context.Context) error {
		settings, err := config.Load(*file)
		if err != nil {
			return err
		}
		return command(ctx, settings, coordinator.Connect(settings), flag.Args(), os.Stdout)
	})
}

func serve(ctx context.Context, file string) error {
	settings, err := config.Load(file)
	if err != nil {
		return err
	}
	for _, one := range settings.Unknown {
		slog.Warn("left out, because this version does not know it", "file", file, "line", one.Line, "entry", one.Name)
	}
	lock, err := coordinator.Alone(settings)
	if err != nil {
		return err
	}
	defer lock.Close()
	s, err := store.Open(ctx, coordinator.Database(settings))
	if err != nil {
		return err
	}
	return errors.Join(coordinator.New(settings, s, coordinator.Connect(settings)).Run(ctx), s.Close())
}

// check the keys. With "-quiet", it only tells by the exit code whether the GitHub App reaches the repositories.
func check(ctx context.Context, settings config.Settings, arguments []string, out io.Writer) error {
	flags := flag.NewFlagSet("check", flag.ContinueOnError)
	flags.SetOutput(out)
	quiet := flags.Bool("quiet", false, "only tell by the exit code whether the GitHub App reaches the repositories")
	if err := flags.Parse(arguments); err != nil {
		return err
	}
	within, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	asked := keys.New(settings.Broker).Fresh()
	if *quiet {
		return coordinator.CanRead(within, settings, asked)
	}
	return coordinator.Check(within, settings, asked, coordinator.Model(settings), out)
}

// command for a person. It changes nothing that the service keeps in its memory.
func command(ctx context.Context, settings config.Settings, outside coordinator.Outside, arguments []string, out io.Writer) error {
	if arguments[0] == "check" { // works without a database
		return check(ctx, settings, arguments[1:], out)
	}
	path := coordinator.Database(settings)
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("the service has not run yet: %w", err)
	}
	s, err := store.Open(ctx, path)
	if err != nil {
		return err
	}
	defer s.Close()
	flags := flag.NewFlagSet(arguments[0], flag.ContinueOnError)
	flags.SetOutput(out)
	switch arguments[0] {
	case "status":
		healthy := flags.Bool("healthy", false, "only tell by the exit code whether the service is alive")
		if err := flags.Parse(arguments[1:]); err != nil {
			return err
		}
		if *healthy {
			if _, alive, err := life.IsAlive(ctx, s, settings.PollSeconds, outside.Now()); !alive || err != nil {
				return errors.Join(errors.New("the service gives no sign of life"), err)
			}
			return nil
		}
		return status(ctx, s, settings, outside, out)
	case "show", "publish":
		job, err := number(arguments[1:])
		if err != nil {
			return err
		}
		title, text, err := s.Text(ctx, job)
		if errors.Is(err, store.ErrUnknown) {
			return fmt.Errorf("job %d has no review", job)
		} else if err != nil {
			return err
		}
		if arguments[0] == "show" {
			_, err := fmt.Fprintf(out, "%s\n\n%s\n", clean(title), clean(text))
			return err
		}
		if err := mayWrite(ctx, s, settings, job); err != nil {
			return err
		}
		if err := s.WriteAgain(ctx, job, 0, false, outside.Now()); err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "job %d is written next, see the log of the service\n", job)
		return err
	case "review":
		deep, force := flags.Bool("deep", false, "the whole change again with the better model"), flags.Bool("force", false, "start also if a soft limit is reached")
		if err := flags.Parse(arguments[1:]); err != nil {
			return err
		}
		return review(ctx, s, settings, outside, flags.Args(), store.Order{Deep: *deep, Force: *force}, out)
	}
	return fmt.Errorf("unknown command %q, there are status, show, review, publish, check and version", arguments[0])
}

// mayWrite says at once why the service would not write a review.
func mayWrite(ctx context.Context, s *store.Store, settings config.Settings, job int64) error {
	name, hasNewer, err := s.WhereFrom(ctx, job)
	if err != nil {
		return err
	}
	publishes, err := rights.NewRepositories(settings, s).Publishes(ctx, name)
	if err != nil {
		return err
	}
	if _, reason := publish.WhyNot(publishes, hasNewer); reason != "" {
		return fmt.Errorf("%s: %s", name, reason)
	}
	return nil
}

func number(arguments []string) (int64, error) {
	if len(arguments) == 1 {
		if job, err := strconv.ParseInt(arguments[0], 10, 64); err == nil && job > 0 {
			return job, nil
		}
	}
	return 0, errors.New("give the number of a job")
}

func status(ctx context.Context, s *store.Store, settings config.Settings, outside coordinator.Outside, out io.Writer) error {
	limits, err := store.LimitsOf(settings.Limits)
	if err != nil {
		return err
	}
	windows, err := s.Windows(ctx, limits, outside.Now())
	if err != nil {
		return err
	}
	const day = "2006-01-02 15:04"
	for _, one := range windows {
		line := fmt.Sprintf("%s: %.2f of %s", one.Name, float64(one.Used)/float64(store.Dollar), one.Amount)
		if one.Hard {
			line += ", hard"
		}
		if !one.Resets.IsZero() {
			line += ", resets " + one.Resets.Local().Format(day)
		}
		fmt.Fprintln(out, line)
	}
	jobs, err := s.Newest(ctx, 20)
	if err != nil {
		return err
	}
	fmt.Fprintln(out)
	for _, job := range jobs {
		more := job.Reason
		switch job.State {
		case "done":
			more = fmt.Sprintf("%s, %d lines", job.Cost, job.Lines)
		case "waiting":
			more = "from " + job.Ready.Local().Format(day) + " " + more
		}
		if job.Post != "" && job.Post != "done" {
			more += fmt.Sprintf(", not written (%s): %s", job.Post, job.PostReason)
		}
		fmt.Fprintf(out, "%5d  %s#%d  %.10s  %s  %s\n", job.ID, job.Repository, job.Number, job.Head, job.State, clean(strings.ReplaceAll(more, "\n", " ")))
	}
	return nil
}

var pullName = regexp.MustCompile(`^([^#\s]+/[^#\s]+)#([1-9][0-9]{0,8})$`)

func review(ctx context.Context, s *store.Store, settings config.Settings, outside coordinator.Outside, arguments []string, wanted store.Order, out io.Writer) error {
	var parts []string
	if len(arguments) == 1 {
		parts = pullName.FindStringSubmatch(arguments[0])
	}
	if parts == nil {
		return errors.New("give the pull request as owner/name#number, after the options")
	}
	which, err := strconv.Atoi(parts[2])
	if err != nil {
		return err
	}
	pull, err := outside.Platform.Pull(ctx, parts[1], which)
	if err != nil {
		return err
	}
	about, err := s.Known(ctx, settings.URL, parts[1])
	if err != nil {
		return fmt.Errorf("the service has not looked at %s yet: %w", parts[1], err)
	}
	if pull.RepositoryNumber != about.Number {
		return errors.New("the platform has another repository under this name")
	}
	if active, err := rights.NewRepositories(settings, s).IsActive(ctx, about.Name); err != nil {
		return err
	} else if !active {
		return fmt.Errorf("%s is not active", about.Name)
	}
	job, _, err := order.Queue{Platform: outside.Platform, Store: s, Now: outside.Now}.Review(ctx, about.Name, about.ID, pull, wanted, nil)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "job %d\n", job)
	return err
}

// clean takes out control characters, with which a title could steer the terminal.
func clean(text string) string {
	return strings.Map(func(one rune) rune {
		if one == '\n' || one == '\t' || unicode.IsPrint(one) {
			return one
		}
		return '?'
	}, text)
}

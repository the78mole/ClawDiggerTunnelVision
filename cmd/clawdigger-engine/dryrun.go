package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/analysers"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/claude"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/lists"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/model"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/report"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/review"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/texts"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/vulnerabilities"
)

// requestTime ends a request whose answer does not come or stops in the middle.
const requestTime = 15 * time.Minute

// names is an option with some of several words, such as "-rules kicad vhdl". Without a word, it is empty.
type names struct {
	chosen *[]string
	from   []string
}

func (n names) String() string {
	if n.chosen == nil {
		return ""
	}
	return strings.Join(*n.chosen, " ")
}

func (n names) Set(text string) error {
	*n.chosen = strings.Fields(text)
	for _, one := range *n.chosen {
		if !slices.Contains(n.from, one) {
			return fmt.Errorf("unknown: %s, possible: %s", one, strings.Join(n.from, ", "))
		}
	}
	return nil
}

// joined makes one argument of an option for several words.
func joined(arguments []string) []string {
	var found []string
	for i := 0; i < len(arguments); i++ {
		name := strings.TrimLeft(arguments[i], "-")
		if arguments[i] == name || name != "rules" && name != "principles" {
			found = append(found, arguments[i])
			continue
		}
		var words []string
		for ; i+1 < len(arguments) && !strings.HasPrefix(arguments[i+1], "-"); i++ {
			words = append(words, arguments[i+1])
		}
		found = append(found, "-"+name+"="+strings.Join(words, " "))
	}
	return found
}

// wanted is what the options say.
type wanted struct {
	repository, base, head, description, output string
	limit                                       *float64
	settings                                    config.Review
}

func read(arguments []string, problem io.Writer) (*wanted, error) {
	w := &wanted{settings: config.Defaults()}
	options := flag.NewFlagSet("clawdigger-engine dry-run", flag.ContinueOnError)
	options.SetOutput(problem)
	options.Usage = func() {
		fmt.Fprintln(problem, "Reviews the change between two commits. Publishes nothing. Reads the API key from ANTHROPIC_API_KEY.")
		options.PrintDefaults()
	}
	options.StringVar(&w.repository, "repo", ".", "local git repository")
	options.StringVar(&w.base, "base", "", "merge base with the target branch (needed)")
	options.StringVar(&w.head, "head", "", "commit to review (needed)")
	options.StringVar(&w.description, "description", "", "file with title and description of the pull request")
	options.StringVar(&w.settings.Model, "model", w.settings.Model, "one of "+strings.Join(model.Names, ", "))
	options.StringVar(&w.settings.Effort, "effort", w.settings.Effort, "one of "+strings.Join(model.Efforts, ", "))
	limit := options.Float64("max-cost", 0, "start no further call once this many dollars are spent (default: no limit)")
	options.StringVar(&w.settings.Language, "language", w.settings.Language, "language of the findings")
	options.Var(names{&w.settings.Principles, config.Principles}, "principles", "clean code principles to check, such as DRY KISS. Without a code: none")
	options.Var(names{&w.settings.Rules, config.Packs}, "rules", "additional rules: "+strings.Join(config.Packs, ", "))
	options.StringVar(&w.output, "output", "clawdigger-review", "folder for the result")
	if err := options.Parse(joined(arguments)); err != nil {
		return nil, err
	}
	options.Visit(func(one *flag.Flag) {
		if one.Name == "max-cost" {
			w.limit = limit
		}
	})
	var err error
	switch {
	case options.NArg() > 0:
		err = fmt.Errorf("unknown argument %s", options.Arg(0))
	case w.base == "" || w.head == "":
		err = errors.New("-base and -head are needed")
	case !slices.Contains(model.Names, w.settings.Model):
		err = errors.New("-model is one of " + strings.Join(model.Names, ", "))
	case !slices.Contains(model.Efforts, w.settings.Effort):
		err = errors.New("-effort is one of " + strings.Join(model.Efforts, ", "))
	}
	w.settings.CleanCode = len(w.settings.Principles) > 0
	if err != nil {
		fmt.Fprintln(problem, "clawdigger:", err)
	}
	return w, err
}

// dryRun reviews a local repository and only writes local files. Gives the exit code of the program.
//
// @relation(REV-023, scope=function)
func dryRun(ctx context.Context, arguments []string, out, problem io.Writer) int {
	w, err := read(arguments, problem)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return 2
	}
	result, err := w.review(ctx)
	var failed *review.ModelError
	if errors.As(err, &failed) {
		fmt.Fprintf(problem, "clawdigger: %v. It cost %.2f $.\n", err, result.Usage.Cost(w.settings.Model))
		return 1
	} else if err != nil {
		fmt.Fprintln(problem, "clawdigger:", err)
		return 2
	}
	if err := write(result, w.output); err != nil {
		fmt.Fprintln(out, result.Markdown())
		fmt.Fprintf(problem, "clawdigger: cannot write the result: %v. The review cost %.2f $.\n", err, result.Cost)
		return 2
	}
	fmt.Fprintf(out, "%d findings, %d dropped, %.2f $. See %s\n", len(result.Findings), len(result.Dropped), result.Cost, filepath.Join(w.output, "review.md"))
	return 0
}

func (w *wanted) review(ctx context.Context) (*review.Result, error) {
	s, err := snapshot.Open(ctx, w.repository, w.base, w.head, snapshot.Options{Ignore: w.settings.Ignore})
	if err != nil {
		return nil, err
	}
	description := ""
	if w.description != "" {
		data, err := os.ReadFile(w.description)
		if err != nil {
			return nil, err
		}
		description = string(data)
	}
	ask, err := claudeWithKey(os.Getenv("ANTHROPIC_API_KEY"), cmp.Or(os.Getenv("ANTHROPIC_BASE_URL"), "https://api.anthropic.com"))
	if err != nil {
		return nil, err
	}
	change, err := review.Readable(s, &w.settings)
	if err != nil {
		return nil, err
	}
	folder, remove, err := snapshot.Folder()
	if err != nil {
		return nil, err
	}
	defer remove()
	check := func(ctx context.Context, number int, files map[string][]byte) ([]analysers.Row, error) {
		return analysers.CheckHere(ctx, number, files, folder)
	}
	published := &lists.Lists{Folder: folder, Client: &http.Client{}, Sources: lists.Sources}
	marker := make([]byte, 8)
	_, _ = rand.Read(marker) // it never fails
	return review.Order{
		Snapshot: s, Change: change, Settings: w.settings, Description: description, Marker: hex.EncodeToString(marker), LookAgain: true,
		Model: &review.Model{Name: w.settings.Model, Effort: w.settings.Effort, MaxCost: w.limit, Send: ask},
		Texts: texts.New(w.settings.Language, nil), Progress: func(review.Progress) error { return nil },
		Analyse: func(ctx context.Context, s *snapshot.Snapshot) ([]report.Report, error) {
			return analysers.Run(ctx, s, check, w.settings.Rules)
		},
		Packages: &vulnerabilities.Finder{Check: check, Refresh: func(ctx context.Context, name string) (string, error) {
			day, err := published.Refresh(ctx, name)
			if err != nil && ctx.Err() == nil {
				err = &analysers.OutputError{Text: err.Error()}
			}
			return day, err
		}},
	}.Run(ctx)
}

// withKey adds the key to every request to the API.
type withKey struct {
	key string
	to  http.RoundTripper
}

func (w withKey) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	request.Header.Set("X-Api-Key", w.key)
	return w.to.RoundTrip(request)
}

func claudeWithKey(key, address string) (func(context.Context, json.RawMessage) (*review.Answer, error), error) {
	if key == "" {
		return nil, errors.New("ANTHROPIC_API_KEY is missing")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 10 * time.Minute
	client := &claude.Client{URL: strings.TrimSuffix(address, "/"), HTTP: &http.Client{
		Transport:     withKey{key, transport},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, // nobody else gets the key
	}}
	return func(ctx context.Context, request json.RawMessage) (*review.Answer, error) {
		within, cancel := context.WithTimeout(ctx, requestTime)
		defer cancel()
		message, err := client.Send(within, request)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			return nil, &review.ModelError{Text: err.Error()}
		}
		return &review.Answer{Message: message.Data}, nil
	}, nil
}

func write(result *review.Result, folder string) error {
	data, err := json.MarshalIndent(result, "", " ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(folder, 0o755); err != nil { //nolint:gosec // as any other file of the user
		return err
	}
	return errors.Join(os.WriteFile(filepath.Join(folder, "review.md"), []byte(result.Markdown()), 0o644), //nolint:gosec // as above
		os.WriteFile(filepath.Join(folder, "review.json"), data, 0o644)) //nolint:gosec // as above
}

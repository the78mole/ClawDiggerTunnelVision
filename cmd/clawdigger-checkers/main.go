// Command clawdigger-checkers does one job for the analysers. clawdigger-sandbox starts it for each, and ends whatever an
// analyser leaves behind.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/analysers"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/run"
)

const maxJob = 200_000_000 // bytes

func main() {
	if code, known := analysers.Tool(os.Args[1:], os.Stdout, os.Stderr); known {
		os.Exit(code)
	}
	lists := flag.String("lists", "/lists", "folder with the lists, one folder for every tool")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "clawdigger-checkers [-lists FOLDER]: reads a job and writes the answer, both as JSON\n"+
			"clawdigger-checkers [-lists FOLDER] test: starts every analyser once")
		flag.PrintDefaults()
	}
	flag.Parse()
	run.MainQuiet(func(ctx context.Context) error {
		switch flag.Arg(0) {
		case "":
			return answer(ctx, os.Stdin, os.Stdout, *lists)
		case "test":
			return test(ctx, os.Stdout, *lists)
		}
		return errors.New("an unknown command")
	})
}

func answer(ctx context.Context, from io.Reader, to io.Writer, lists string) error {
	job, err := io.ReadAll(io.LimitReader(from, maxJob+1))
	if err != nil {
		return err
	}
	if len(job) > maxJob {
		return errors.New("the job is too long")
	}
	_, err = to.Write(analysers.Answer(ctx, job, lists))
	return err
}

// samples are names of files, one for every analyser.
var samples = []string{"a.py", "a.sh", ".github/workflows/a.yml", "Dockerfile", "a.js", "a.c", "a.cpp", "a.html", "a.json", "a.zsh", "a.ino", "a.vhd",
	"a.rs", "Cargo.lock", "a.go"}

const workflow = "on: push\njobs: {a: {runs-on: ubuntu-latest, steps: [{run: echo}]}}\n"

// test starts every analyser once, because a program in its place says little.
//
// @relation(DEL-004, scope=function)
func test(ctx context.Context, to io.Writer, lists string) error {
	failed := 0
	for number, one := range analysers.All {
		sample := sampleFor(one)
		content := ""
		if sample == ".github/workflows/a.yml" {
			content = workflow
		}
		state := "works"
		if _, err := analysers.CheckHere(ctx, number, map[string][]byte{sample: []byte(content)}, lists); err != nil {
			failed++
			var known bool
			if state, known = analysers.State(err); !known {
				state = "failed: " + err.Error()
			}
		}
		fmt.Fprintf(to, "%s (%s): %s\n", one.Name, sample, state)
	}
	if failed > 0 {
		return fmt.Errorf("%d analysers do not work", failed)
	}
	return nil
}

func sampleFor(one analysers.Analyser) string {
	for _, sample := range samples {
		if one.Applies(sample) {
			return sample
		}
	}
	return ""
}

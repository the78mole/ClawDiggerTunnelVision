// Command clawdigger-engine does one review. clawdigger-sandbox starts it for each in a container that has nothing, and its input
// and output are the connection to the coordinator.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/analysers"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/job"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/run"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/version"
)

func main() {
	// Some analysers are part of this program. A dry run starts it again for them.
	if code, known := analysers.Tool(os.Args[1:], os.Stdout, os.Stderr); known {
		os.Exit(code)
	}
	if len(os.Args) > 1 && os.Args[1] == "dry-run" {
		code := 0
		run.MainQuiet(func(ctx context.Context) error {
			code = dryRun(ctx, os.Args[2:], os.Stdout, os.Stderr)
			return nil
		})
		os.Exit(code)
	}
	shown := flag.Bool("version", false, "show the version")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "clawdigger-engine: does one review for the coordinator over input and output\n"+
			"clawdigger-engine dry-run -h: reviews a local repository and publishes nothing")
		flag.PrintDefaults()
	}
	flag.Parse()
	run.MainQuiet(func(ctx context.Context) error {
		switch {
		case *shown:
			fmt.Println("clawdigger", version.Number)
			return nil
		case flag.NArg() == 0:
			return job.Do(ctx, os.Stdin, os.Stdout)
		}
		return errors.New("an unknown command")
	})
}

package analysers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strconv"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
)

// Checks whether VHDL files can be read at all, with the parser of GHDL. "ghdl -f" only reads the files and lists their
// design units. It neither compiles nor runs them, so that missing packages and libraries are no errors.
//
// @relation(REV-062, scope=file)

// standards of the language, whose words differ. A file is only broken if none of them can read it.
var standards = []string{"08", "93", "19"}

var ghdlError = regexp.MustCompile(`(?m)^\./.+?:(\p{Nd}+):\p{Nd}+:error: (.*)$`)

func checkVHDL(file string, _ []byte, to io.Writer) error {
	var first *mistake
	for _, standard := range standards {
		found, err := readVHDL(file, standard)
		if err != nil || found == nil {
			return err
		}
		if first == nil {
			first = found
		}
	}
	return first.print(file, to)
}

// readVHDL gives the first error.
func readVHDL(file, standard string) (*mistake, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// "--" would be read as a file, but every name begins with "./".
	command := exec.CommandContext(ctx, "ghdl", "-f", "--std="+standard, "-frelaxed", file)
	outputs := [2]limited{{left: maxOutput, full: cancel}, {left: maxOutput, full: cancel}}
	command.Stdout, command.Stderr = &outputs[0], &outputs[1]
	err := command.Run()
	var ended *exec.ExitError
	if ctx.Err() != nil || err != nil && !errors.As(err, &ended) {
		return nil, fmt.Errorf("ghdl: %w", errors.Join(err, ctx.Err()))
	}
	problem := oneBreak.Replace(outputs[1].data.String())
	if match := ghdlError.FindStringSubmatch(problem + "\n" + oneBreak.Replace(outputs[0].data.String())); match != nil {
		line, err := strconv.Atoi(ascii(match[1]))
		return &mistake{line, match[2]}, err
	}
	if err != nil {
		return nil, fmt.Errorf("ghdl, exit code %d: %s", command.ProcessState.ExitCode(), characters.First(characters.Strip(problem), 200))
	}
	return nil, nil
}

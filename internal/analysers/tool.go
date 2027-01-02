package analysers

import (
	"bufio"
	"fmt"
	"io"
	"os"
)

// Tool is one of our own small analysers: syntax, emulation, vhdl and rustsec. CheckHere starts each as a process of its
// own, in the folder with the files. It prints one JSON object per message. known: there is a tool of this name.
func Tool(arguments []string, out, problem io.Writer) (code int, known bool) {
	if len(arguments) == 0 {
		return 0, false
	}
	to := bufio.NewWriter(out)
	var err error
	switch files := arguments[1:]; arguments[0] {
	case "syntax":
		err = forEach(files, to, checkSyntax)
	case "emulation":
		err = forEach(files, to, checkEmulation)
	case "vhdl":
		err = forEach(files, to, checkVHDL)
	case "rustsec":
		if code, err = compareRust(files, to); code != 0 {
			fmt.Fprintln(problem, err)
			return code, true
		}
	default:
		return 0, false
	}
	if err == nil {
		err = to.Flush()
	}
	if err != nil {
		fmt.Fprintln(problem, err)
		return 1, true
	}
	return 0, true
}

// forEach gives every file to a tool, which writes its messages.
func forEach(files []string, to io.Writer, check func(file string, data []byte, to io.Writer) error) error {
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err == nil {
			err = check(file, data, to)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
	}
	return nil
}

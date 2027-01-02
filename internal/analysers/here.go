package analysers

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"iter"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

const (
	timeout   = 180 * time.Second // for one start of a program
	maxOutput = 200_000_000       // bytes, for each of the two outputs of a program
)

// CheckHere lets the analyser with this place in All read files on this computer. lists is the folder with the lists, one
// folder for every tool. The program itself has to hand its arguments to Tool, because the small analysers of our own are
// started as processes, too. So a hostile file can only end such a process.
func CheckHere(ctx context.Context, number int, files map[string][]byte, lists string) ([]Row, error) {
	if number < 0 || number >= len(All) {
		return nil, &OutputError{"no such analyser"}
	}
	one := All[number]
	program, err := find(one)
	if err != nil {
		return nil, err
	}
	folder, remove, err := snapshot.Folder()
	if err != nil {
		return nil, err
	}
	defer remove()
	source, config := filepath.Join(folder, "source"), filepath.Join(folder, "config")
	if err := write(files, source); err != nil {
		return nil, err
	}
	if err := os.Mkdir(config, 0o700); err != nil {
		return nil, err
	}
	for _, name := range one.settings {
		if err := os.WriteFile(filepath.Join(config, name), []byte(settings[name]), 0o600); err != nil {
			return nil, err
		}
	}
	gaps := strings.NewReplacer("{config}", config, "{list}", filepath.Join(lists, one.List, "list"))
	var options, names []string
	for _, part := range one.command[1:] {
		options = append(options, gaps.Replace(part))
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		names = append(names, "./"+name) // so that a file named like an option is not read as one
	}
	calls := [][]string{names}
	if one.oneByOne {
		calls = slices.Collect(slices.Chunk(names, 1))
	}
	found := &rows{source: []string{source}}
	if resolved, err := filepath.EvalSymlinks(source); err == nil && resolved != source {
		found.source = append(found.source, resolved)
	}
	for _, chosen := range calls {
		if err := one.call(ctx, source, program, slices.Concat(options, chosen), found); err != nil {
			return nil, err
		}
	}
	if one.anyOrder {
		slices.SortStableFunc(found.found, func(a, b Row) int {
			return cmp.Or(ComparePaths(a.Path, b.Path), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Rule, b.Rule), cmp.Compare(a.Text, b.Text))
		})
	}
	return found.found, nil
}

// find the program of an analyser.
func find(one Analyser) (string, error) {
	if one.needs != "" {
		if _, err := exec.LookPath(one.needs); err != nil {
			return "", ErrNotInstalled
		}
	}
	if one.command[0] == "" {
		return os.Executable()
	}
	program, err := exec.LookPath(one.command[0])
	if err != nil {
		return "", ErrNotInstalled
	}
	return program, nil
}

func (a Analyser) call(ctx context.Context, folder, program string, arguments []string, to *rows) error {
	out, problem, code, err := start(ctx, folder, program, arguments)
	if err != nil {
		return err
	}
	return a.read(out, problem, code, to)
}

// read what a program has printed until its end.
func (a Analyser) read(out, problem string, code int, to *rows) error {
	if code != 0 && code != a.found {
		return &OutputError{fmt.Sprintf("exit code %d: %s", code, characters.First(characters.Strip(problem), 300))}
	}
	return a.parse(out, problem, to)
}

// start a program and wait for its end. Whatever it has started ends with it after a timeout.
func start(ctx context.Context, folder, program string, arguments []string) (out, problem string, code int, err error) {
	within, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	command := exec.CommandContext(within, program, arguments...)
	command.Dir = folder
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error { return syscall.Kill(-command.Process.Pid, syscall.SIGKILL) }
	command.WaitDelay = 5 * time.Second // another process could keep the output open
	outputs := [2]limited{{left: maxOutput, full: cancel}, {left: maxOutput, full: cancel}}
	command.Stdout, command.Stderr = &outputs[0], &outputs[1]
	err = command.Run()
	var ended *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return "", "", 0, ctx.Err()
	case outputs[0].left < 0 || outputs[1].left < 0:
		return "", "", 0, &OutputError{"the output is too long"}
	case within.Err() != nil:
		return "", "", 0, &OutputError{fmt.Sprintf("stopped after %d s", int(timeout.Seconds()))}
	case err != nil && !errors.As(err, &ended):
		return "", "", 0, &OutputError{err.Error()}
	}
	code = command.ProcessState.ExitCode()
	if status, ok := command.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		code = -int(status.Signal())
	}
	return oneBreak.Replace(outputs[0].data.String()), oneBreak.Replace(outputs[1].data.String()), code, nil
}

// limited keeps the output up to a size, and ends the program after that.
type limited struct {
	data bytes.Buffer
	left int
	full func()
}

func (l *limited) Write(part []byte) (int, error) {
	if l.left -= len(part); l.left < 0 {
		l.full()
		return 0, errors.New("too long")
	}
	return l.data.Write(part)
}

// write the files below a new folder, and nowhere else.
func write(files map[string][]byte, folder string) error {
	if err := os.Mkdir(folder, 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if !filepath.IsLocal(name) || slices.Contains(strings.Split(name, "/"), "..") {
			return &OutputError{"unsafe path: " + snapshot.Shown(name)}
		}
		if err := root.MkdirAll(path.Dir(name), 0o700); err != nil {
			return &OutputError{err.Error()}
		}
		if err := root.WriteFile(name, disarm(files[name]), 0o600); err != nil {
			return &OutputError{err.Error()}
		}
	}
	return nil
}

// directives are comments that switch off rules, with what has to follow the name of the tool.
var directives = []struct{ tool, then string }{{"oxlint", "-disable"}, {"eslint", "-disable"}, {"biome", "-ignore"}, {"ast-grep", "-ignore"}}

// disarm makes the directives unreadable for analysers that have no option to ignore them. The pull request must not decide
// what is reported about it. Every other character stays in its place.
func disarm(content []byte) []byte {
	content = bytes.Clone(content)
	for _, one := range directives {
		for at := range places(content, one.tool) {
			if bytes.HasPrefix(content[at+len(one.tool):], []byte(one.then)) {
				hide(content[at:], one.tool)
			}
		}
	}
	const tool = "shellcheck"
	end, last := 0, 0 // of the line, and where its last "disable=" is
	for at := range places(content, tool) {
		if at >= end {
			end = len(content)
			if size := bytes.IndexByte(content[at:], '\n'); size >= 0 {
				end = at + size
			}
			last = at + lastDisable(content[at:end])
		}
		if next := at + len(tool); next < last && (content[next] == ' ' || content[next] == '\t') {
			hide(content[at:], tool)
		}
	}
	return content
}

// places of a word, from the first to the last.
func places(content []byte, word string) iter.Seq[int] {
	return func(yield func(int) bool) {
		for at := 0; ; at += len(word) {
			next := bytes.Index(content[at:], []byte(word))
			if next < 0 || !yield(at+next) {
				return
			}
			at += next
		}
	}
}

func hide(content []byte, word string) { copy(content, strings.Repeat("x", len(word))) }

// lastDisable gives the place of the last "disable=" that is a word of its own, or 0.
func lastDisable(line []byte) int {
	for {
		at := bytes.LastIndex(line, []byte("disable="))
		if at <= 0 {
			return 0
		}
		if before := line[at-1]; before != '_' && (before < '0' || before > '9') && (before|0x20 < 'a' || before|0x20 > 'z') {
			return at
		}
		line = line[:at]
	}
}

// relative gives the path of the repository for a file in one of these folders, which are names of the same one.
func relative(file string, folders []string) string {
	file = clean(file)
	for _, folder := range folders {
		if file == folder {
			return "."
		}
		if inside, ok := strings.CutPrefix(file, folder+"/"); ok {
			return inside
		}
	}
	return file
}

// clean leaves out what has no meaning in a path. Unlike path.Clean it keeps "..", and two slashes at the start.
func clean(file string) string {
	rest := strings.TrimLeft(file, "/")
	start := file[:len(file)-len(rest)]
	if len(start) > 2 {
		start = "/"
	}
	parts := slices.DeleteFunc(strings.Split(rest, "/"), func(part string) bool { return part == "" || part == "." })
	if len(parts) == 0 && start == "" {
		return "."
	}
	return start + strings.Join(parts, "/")
}

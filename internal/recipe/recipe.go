// Package recipe builds small git repositories for tests. The same recipe always gives the same commits. Nothing but
// tests uses it.
package recipe

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// File of a commit. Both texts have one character for every byte, so that they can contain anything.
type File struct {
	Path string  `json:"path"`
	Data *string `json:"data"` // null: the file is deleted
	Mode string  `json:"mode"` // empty: 100644
	// Times is how often Data stands in the file, if it is more than once.
	Times int `json:"times"`
}

// Commit changes files of its first parent.
type Commit struct {
	Files   []File `json:"files"`
	Parents []int  `json:"parents"` // places in the list
}

func raw(text string) []byte {
	data := make([]byte, 0, len(text))
	for _, one := range text {
		data = append(data, byte(one))
	}
	return data
}

// Path gives the real name of a file of a recipe.
func Path(text string) string { return string(raw(text)) }

// Build a bare repository, and give its folder and the names of the commits.
func Build(t testing.TB, commits []Commit) (folder string, names []string) {
	t.Helper()
	folder = t.TempDir()
	git := func(in string, arguments ...string) string {
		command := exec.Command("git", append([]string{"-C", folder}, arguments...)...)
		command.Stdin = strings.NewReader(in)
		out, err := command.CombinedOutput()
		if err != nil {
			t.Fatal(arguments, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	git("", "init", "-q", "--bare")
	var stream strings.Builder
	for i, one := range commits {
		fmt.Fprintf(&stream, "commit refs/heads/c%d\nmark :%d\ncommitter x <x@example.com> %d +0000\ndata 1\nx\n", i, i+1, 1_700_000_000+i)
		for place, parent := range one.Parents {
			fmt.Fprintf(&stream, "%s :%d\n", map[bool]string{true: "from", false: "merge"}[place == 0], parent+1)
		}
		for _, file := range one.Files {
			path := quoted(raw(file.Path))
			if file.Data == nil {
				fmt.Fprintf(&stream, "D %s\n", path)
				continue
			}
			mode, data := file.Mode, bytes.Repeat(raw(*file.Data), max(1, file.Times))
			if mode == "" {
				mode = "100644"
			}
			fmt.Fprintf(&stream, "M %s inline %s\ndata %d\n%s\n", mode, path, len(data), data)
		}
		stream.WriteString("\n")
	}
	git(stream.String(), "fast-import", "--quiet")
	for i := range commits {
		names = append(names, git("", "rev-parse", fmt.Sprintf("refs/heads/c%d", i)))
	}
	return folder, names
}

func quoted(path []byte) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, one := range path {
		fmt.Fprintf(&out, `\%03o`, one)
	}
	out.WriteByte('"')
	return out.String()
}

// Cases reads fixed examples from testdata. The last version in Python has written most of them down, so nobody can write them anew.
func Cases[T any](t testing.TB, file string) T {
	t.Helper()
	var found T
	data, err := os.ReadFile(file)
	if err == nil {
		err = json.Unmarshal(data, &found)
	}
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// Package snapshot is a read-only view of one commit and its change against a base commit.
//
// Everything is read from the git objects, never from a working copy. A symbolic link in a pull request can therefore not
// lead to files of this computer. Names of files are as git has them, also if they are no text, see Shown.
package snapshot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	maxLines  = 400
	maxHits   = 100
	maxNames  = 500
	maxHit    = 300 // characters of one line
	timeout   = 2 * time.Minute
	binaryIn  = 8000 // the first bytes tell whether a file is a binary one
	patience  = time.Minute
	errorText = 2000
	maxOutput = 400 << 20 // bytes. A small pack can hold files of any size
)

// Empty is the tree without any file, which git knows in every repository.
const Empty = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

var (
	commit = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
	hunk   = regexp.MustCompile(`^@@ -[0-9]+(?:,([0-9]+))? \+([0-9]+)(?:,([0-9]+))? @@`)
)

// Error means that the repository or a commit cannot be read.
type Error struct{ Text string }

func (e *Error) Error() string { return e.Text }

// Entry is a file in the tree of the commit.
type Entry struct {
	Mode string
	Size int
}

// Regular says whether it is a file with content, no link and no other repository.
func (e Entry) Regular() bool { return e.Mode == "100644" || e.Mode == "100755" }

// Options of a snapshot.
type Options struct {
	Ignore []string // patterns of files whose change is left out. They can still be read
	// Since is the commit of an earlier review. Then only what is new since then counts as the change, without what came
	// from the target branch.
	Since string
	Only  []string // only these files count as the change. Empty: all of them
}

// Snapshot is the commit Head and its change since Base. What was read once is kept, so it is for one goroutine.
type Snapshot struct {
	Options
	Repository string
	Base, Head string
	ctx        context.Context //nolint:containedctx // the work on one review, which ends with it

	tree    map[string]Entry
	names   []string // of the tree, in the order of git
	start   string
	touched *[]string
	moved   *[]string
	lines   map[string]map[int]bool
}

// Open resolves the names to commits. base must be the merge base.
func Open(ctx context.Context, repository, base, head string, options Options) (*Snapshot, error) {
	s := &Snapshot{Options: options, Repository: repository, ctx: ctx}
	var err error
	for _, one := range []struct {
		name string
		to   *string
	}{{base, &s.Base}, {head, &s.Head}, {options.Since, &s.Since}} {
		if one.name == "" && one.to == &s.Since {
			continue
		}
		if *one.to, err = s.resolve(one.name); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Whole is a commit without a change: every line of its files counts as new.
func Whole(ctx context.Context, repository, head string, options Options) (*Snapshot, error) {
	s := &Snapshot{Options: options, Repository: repository, Base: Empty, ctx: ctx}
	var err error
	s.Head, err = s.resolve(head)
	return s, err
}

// IsWhole says whether there is no change.
func (s *Snapshot) IsWhole() bool { return s.Base == Empty }

// With gives the same commits with other options.
func (s *Snapshot) With(options Options) *Snapshot {
	return &Snapshot{Options: options, Repository: s.Repository, Base: s.Base, Head: s.Head, ctx: s.ctx, tree: s.tree, names: s.names}
}

// WithoutSince is the whole change, also after a push.
func (s *Snapshot) WithoutSince() *Snapshot {
	options := s.Options
	options.Since = ""
	return s.With(options)
}

// Reversed is the same change backwards: what Head no longer has counts as added. After a push, only what it removed.
func (s *Snapshot) Reversed() (*Snapshot, error) {
	start, err := s.from()
	if err != nil {
		return nil, err
	}
	return &Snapshot{Options: Options{Ignore: s.Ignore, Only: s.Only}, Repository: s.Repository, Base: s.Head, Head: start, ctx: s.ctx}, nil
}

func (s *Snapshot) resolve(name string) (string, error) {
	out, err := s.git("rev-parse", "--verify", "--end-of-options", name+"^{commit}")
	if err != nil {
		return "", err
	}
	found := strings.TrimSpace(string(out))
	if !commit.MatchString(found) {
		return "", &Error{"not a commit: " + name}
	}
	return found, nil
}

func (s *Snapshot) git(arguments ...string) ([]byte, error) {
	return s.run(nil, []int{0}, arguments...)
}

// run gives the output if the program ends with one of the allowed codes.
func (s *Snapshot) run(in []byte, allowed []int, arguments ...string) ([]byte, error) {
	within, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()
	command := exec.CommandContext(within, "git", append([]string{"-C", s.Repository}, arguments...)...)
	out, problem := limited{left: maxOutput}, limited{left: maxOutput}
	command.Stdin, command.Stdout, command.Stderr = bytes.NewReader(in), &out, &problem
	err := command.Run()
	if s.ctx.Err() != nil {
		return nil, s.ctx.Err()
	}
	if out.left < 0 || problem.left < 0 {
		return nil, &Error{fmt.Sprintf("git %s gives more than %d MB", arguments[0], maxOutput>>20)}
	}
	if within.Err() != nil {
		return nil, &Error{fmt.Sprintf("git %s took longer than %s", arguments[0], timeout)}
	}
	var ended *exec.ExitError
	if err != nil && !errors.As(err, &ended) {
		return nil, err
	}
	if !slices.Contains(allowed, command.ProcessState.ExitCode()) {
		text := strings.TrimSpace(Decode(problem.data.Bytes()))
		// The model reads this, and where the repository lies is none of its business. A short path such as "." tells nothing.
		if filepath.IsAbs(s.Repository) {
			text = strings.ReplaceAll(text, s.Repository, "the repository")
		}
		return nil, &Error{text[:min(len(text), errorText)]}
	}
	return out.data.Bytes(), nil
}

// limited keeps the output up to a size. After that, git ends because nobody takes it any more.
type limited struct {
	data bytes.Buffer
	left int
}

func (l *limited) Write(part []byte) (int, error) {
	if l.left -= len(part); l.left < 0 {
		return 0, errors.New("too long")
	}
	return l.data.Write(part)
}

// Tree of the commit by path.
func (s *Snapshot) Tree() (map[string]Entry, error) {
	if s.tree != nil {
		return s.tree, nil
	}
	out, err := s.git("ls-tree", "-r", "-l", "-z", s.Head)
	if err != nil {
		return nil, err
	}
	found, names := map[string]Entry{}, []string{}
	for line := range strings.SplitSeq(string(out), "\x00") {
		about, name, ok := strings.Cut(line, "\t")
		fields := strings.Fields(about) // mode, type, object, size
		if !ok || len(fields) != 4 {
			continue
		}
		size, _ := strconv.Atoi(fields[3]) // "-" for another repository
		found[name] = Entry{fields[0], size}
		names = append(names, name)
	}
	s.tree, s.names = found, names
	return found, nil
}

// Names of all files, in the order of git.
func (s *Snapshot) Names() ([]string, error) {
	_, err := s.Tree()
	return s.names, err
}

// IsRegular says whether the commit has this file, with content.
func (s *Snapshot) IsRegular(path string) (bool, error) {
	tree, err := s.Tree()
	return tree[path].Regular(), err
}

// Content of a regular file.
func (s *Snapshot) Content(path string) ([]byte, error) {
	if regular, err := s.IsRegular(path); err != nil {
		return nil, err
	} else if !regular {
		return nil, &Error{"no such file: " + Shown(path)}
	}
	return s.git("cat-file", "blob", s.Head+":"+path)
}

// Beginning is the first bytes of a regular file, without reading a large one as a whole.
func (s *Snapshot) Beginning(path string, count int) ([]byte, error) {
	tree, err := s.Tree()
	if err != nil {
		return nil, err
	}
	within, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()
	command := exec.CommandContext(within, "git", "-C", s.Repository, "cat-file", "blob", s.Head+":"+path)
	out, err := command.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := command.Start(); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(out, int64(count)))
	cancel()
	_ = command.Wait() // it was ended on purpose
	if s.ctx.Err() != nil {
		return nil, s.ctx.Err()
	}
	if err != nil || len(data) < min(count, tree[path].Size) {
		return nil, &Error{"cannot read " + Shown(path)}
	}
	return data, nil
}

// Contents of several regular files at once. Others are left out, and names with a line break.
func (s *Snapshot) Contents(paths []string) (map[string][]byte, error) {
	tree, err := s.Tree()
	if err != nil {
		return nil, err
	}
	names := slices.DeleteFunc(slices.Clone(paths), func(path string) bool { return !tree[path].Regular() || strings.Contains(path, "\n") })
	var request strings.Builder
	for _, path := range names {
		request.WriteString(s.Head + ":" + path + "\n")
	}
	raw, err := s.run([]byte(request.String()), []int{0}, "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	found := map[string][]byte{}
	for _, path := range names {
		about, rest, ok := bytes.Cut(raw, []byte("\n"))
		fields := bytes.Fields(about)
		size := -1
		if ok && len(fields) == 3 {
			size, err = strconv.Atoi(string(fields[2]))
		}
		if err != nil || size < 0 || len(rest) < size+1 {
			return nil, &Error{"cannot read " + Shown(path)}
		}
		found[path], raw = rest[:size], rest[size+1:]
	}
	return found, nil
}

// BaseContent is the file before the change. exists: there was a regular one.
func (s *Snapshot) BaseContent(path string) (data []byte, exists bool, err error) {
	return s.contentIn(s.Base, path)
}

// StartContent is the same for the state with which Head is compared, after a push the earlier review.
func (s *Snapshot) StartContent(path string) (data []byte, exists bool, err error) {
	start, err := s.from()
	if err != nil {
		return nil, false, err
	}
	return s.contentIn(start, path)
}

func (s *Snapshot) contentIn(state, path string) (data []byte, exists bool, err error) {
	entry, err := s.git("ls-tree", "-z", state, "--", ":(literal)"+path)
	if err != nil || !bytes.HasPrefix(entry, []byte("100644 ")) && !bytes.HasPrefix(entry, []byte("100755 ")) {
		return nil, false, err
	}
	data, err = s.git("cat-file", "blob", state+":"+path)
	return data, err == nil, err
}

// from is the state with which Head is compared.
//
// For a push this is the earlier commit as it would be with the present target branch. So nothing that only came from there
// looks like a change. Where both sides had changed the same lines, it contains the marks of the conflict, and the change
// shows how it was solved.
func (s *Snapshot) from() (string, error) {
	if s.start != "" {
		return s.start, nil
	}
	if s.Since == "" {
		s.start = s.Base
		return s.start, nil
	}
	made, err := s.run(nil, []int{0, 1}, "merge-tree", "--write-tree", "--no-messages", s.Since, s.Base)
	var problem *Error
	if errors.As(err, &problem) { // for example without a common commit
		s.start = s.Since
		return s.start, nil
	} else if err != nil {
		return "", err
	}
	first, _, _ := bytes.Cut(made, []byte("\n"))
	s.start = string(first)
	return s.start, nil
}

// scope has the arguments for "git diff": both commits and the files that count.
func (s *Snapshot) scope() ([]string, error) {
	start, err := s.from()
	if err != nil {
		return nil, err
	}
	scope := []string{start, s.Head, "--"}
	for _, path := range s.Only {
		scope = append(scope, ":(literal)"+path)
	}
	if len(s.Only) == 0 {
		scope = append(scope, ".")
	}
	for _, pattern := range s.Ignore {
		scope = append(scope, ":(exclude,glob)"+pattern)
	}
	return scope, nil
}

func (s *Snapshot) diff(options ...string) ([]byte, error) {
	scope, err := s.scope()
	if err != nil {
		return nil, err
	}
	return s.git(append(options, scope...)...)
}

// Count is the number of added lines of a changed file.
type Count struct {
	Path  string
	Lines int
}

// LineCounts of every changed file, in the order of git. Binary files are left out.
func (s *Snapshot) LineCounts() ([]Count, error) {
	out, err := s.diff("diff", "--numstat", "-z", "--no-renames", "--no-ext-diff", "--no-textconv")
	if err != nil {
		return nil, err
	}
	var found []Count
	for line := range strings.SplitSeq(string(out), "\x00") {
		fields := strings.SplitN(line, "\t", 3)
		if len(fields) != 3 {
			continue
		}
		if added, err := strconv.Atoi(fields[0]); err == nil {
			found = append(found, Count{fields[2], added})
		}
	}
	return found, nil
}

func (s *Snapshot) namesOf(which ...string) ([]string, error) {
	out, err := s.git(append([]string{"diff", "--name-only", "-z", "--no-renames"}, which...)...)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(strings.Split(string(out), "\x00"), func(name string) bool { return name == "" }), nil
}

// TouchedFiles are the changed files, also deleted ones.
func (s *Snapshot) TouchedFiles() ([]string, error) {
	if s.touched == nil {
		scope, err := s.scope()
		if err != nil {
			return nil, err
		}
		found, err := s.namesOf(scope...)
		if err != nil {
			return nil, err
		}
		s.touched = &found
	}
	return *s.touched, nil
}

// ChangedFiles are those that still exist.
func (s *Snapshot) ChangedFiles() ([]string, error) {
	touched, err := s.TouchedFiles()
	if err != nil {
		return nil, err
	}
	tree, err := s.Tree()
	return slices.DeleteFunc(slices.Clone(touched), func(path string) bool { _, exists := tree[path]; return !exists }), err
}

// Touches says whether the change contains a file that one of the patterns covers.
func (s *Snapshot) Touches(patterns []string) (bool, error) {
	start, err := s.from()
	if err != nil {
		return false, err
	}
	scope := []string{start, s.Head, "--"}
	for _, pattern := range patterns {
		scope = append(scope, ":(glob)"+pattern)
	}
	named, err := s.namesOf(scope...)
	if err != nil {
		return false, err
	}
	touched, err := s.TouchedFiles()
	known := setOf(touched)
	return slices.ContainsFunc(named, func(path string) bool { return known[path] }), err
}

func setOf(names []string) map[string]bool {
	found := make(map[string]bool, len(names))
	for _, name := range names {
		found[name] = true
	}
	return found
}

// AllFiles of the whole change, also those that Ignore leaves out.
func (s *Snapshot) AllFiles() ([]string, error) { return s.namesOf(s.Base, s.Head) }

// UnreadFiles are those of the whole change that Ignore leaves out. before: those that the review of Since left out. They still
// count, also if Ignore does not name them any more, because only what is new since then is read.
func (s *Snapshot) UnreadFiles(before []string) ([]string, error) {
	read, err := s.WithoutSince().TouchedFiles()
	if err != nil {
		return nil, err
	}
	known, earlier := setOf(read), setOf(before)
	all, err := s.AllFiles()
	return slices.DeleteFunc(all, func(path string) bool { return known[path] && (s.Since == "" || !earlier[path]) }), err
}

// MovedFiles are all that differ from the earlier review, also through the target branch.
func (s *Snapshot) MovedFiles() ([]string, error) {
	if s.moved == nil {
		from := s.Since
		if from == "" {
			from = s.Base
		}
		found, err := s.namesOf(from, s.Head)
		if err != nil {
			return nil, err
		}
		s.moved = &found
	}
	return *s.moved, nil
}

// RenamedFiles has the earlier path of the files that were renamed, also if their content changed a little.
func (s *Snapshot) RenamedFiles() (map[string]string, error) {
	out, err := s.diff("diff", "--name-status", "-z", "--find-renames", "--diff-filter=R", "--no-ext-diff")
	if err != nil {
		return nil, err
	}
	parts, found := strings.Split(string(out), "\x00"), map[string]string{}
	for i := 0; i+2 < len(parts); i += 3 {
		found[parts[i+2]] = parts[i+1]
	}
	return found, nil
}

// ChangedLines are the numbers of the added or changed lines of every file in Head.
func (s *Snapshot) ChangedLines() (map[string]map[int]bool, error) {
	if s.lines != nil {
		return s.lines, nil
	}
	changed, err := s.ChangedFiles()
	if err != nil {
		return nil, err
	}
	found := map[string]map[int]bool{}
	if s.IsWhole() {
		contents, err := s.Contents(changed)
		if err != nil {
			return nil, err
		}
		for path, data := range contents {
			lines := map[int]bool{}
			if !IsBinary(data) {
				for number := range SplitLines(data) {
					lines[number+1] = true
				}
			}
			found[path] = lines
		}
		s.lines = found
		return found, nil
	}
	start, err := s.from()
	if err != nil {
		return nil, err
	}
	for _, path := range changed {
		lines, err := s.linesOf(path, s.Base)
		if err != nil {
			return nil, err
		}
		if s.Since != "" {
			fresh, err := s.linesOf(path, start)
			if err != nil {
				return nil, err
			}
			for number := range lines {
				if !fresh[number] {
					delete(lines, number)
				}
			}
		}
		found[path] = lines
	}
	s.lines = found
	return found, nil
}

func (s *Snapshot) linesOf(path, base string) (map[int]bool, error) {
	out, err := s.git("diff", "--unified=0", "--no-renames", "--no-ext-diff", "--no-textconv", "--no-color", base, s.Head, "--", ":(literal)"+path)
	if err != nil {
		return nil, err
	}
	lines := map[int]bool{}
	for _, line := range SplitLines(out) {
		if match := hunk.FindStringSubmatch(line); match != nil {
			start, _ := strconv.Atoi(match[2])
			for number := start; number < start+countOf(match[3]); number++ {
				lines[number] = true
			}
		}
	}
	return lines, nil
}

// countOf lines in the head of a hunk. git leaves out a 1.
func countOf(text string) int {
	if text == "" {
		return 1
	}
	count, _ := strconv.Atoi(text)
	return count
}

// RemovedLines is the text of the lines that the change removes or replaces.
func (s *Snapshot) RemovedLines() ([]string, error) {
	out, err := s.diff("diff", "--unified=0", "--no-renames", "--no-ext-diff", "--no-textconv", "--no-color")
	if err != nil {
		return nil, err
	}
	var removed []string
	left := 0
	for _, line := range SplitLines(out) {
		if text, ok := strings.CutPrefix(line, "-"); ok && left > 0 {
			removed = append(removed, text)
			left--
		} else if match := hunk.FindStringSubmatch(line); match != nil {
			left = countOf(match[1])
		}
	}
	return removed, nil
}

// maxDiff is the size in bytes from which on a diff only names deleted files. A model can read about twice as much, and the rest of
// the request needs room, too.
const maxDiff = 1_500_000

// Diff is the whole change as text, without the content of binary files. If it is very large, it also lacks the content of the
// files that OmittedFiles names, because what is left matters more than what is gone.
func (s *Snapshot) Diff(context int) (string, error) {
	out, err := s.patch(context)
	if err == nil && len(out) > maxDiff {
		out, err = s.patch(context, "--irreversible-delete")
	}
	return Decode(out), err
}

func (s *Snapshot) patch(context int, more ...string) ([]byte, error) {
	return s.diff(append([]string{"-c", "core.quotePath=false", "diff", fmt.Sprintf("--unified=%d", context), "--find-renames", "--no-ext-diff", "--no-textconv",
		"--no-color"}, more...)...)
}

// OmittedFiles are deleted ones whose content is not in Diff with so many lines around a change.
func (s *Snapshot) OmittedFiles(context int) ([]string, error) {
	if out, err := s.patch(context); err != nil || len(out) <= maxDiff {
		return nil, err
	}
	out, err := s.diff("diff", "--name-only", "-z", "--find-renames", "--diff-filter=D", "--no-ext-diff")
	if err != nil {
		return nil, err
	}
	return strings.FieldsFunc(string(out), func(one rune) bool { return one == 0 }), nil
}

// Read gives lines of a file with their numbers up to the line end, but never more than some hundred.
func (s *Snapshot) Read(path string, start, end int) (string, error) {
	data, err := s.Content(path)
	if err != nil {
		return "", err
	}
	if IsBinary(data) {
		return fmt.Sprintf("%s is a binary file with %d bytes", Shown(path), len(data)), nil
	}
	lines := SplitLines(data)
	start = max(1, start)
	last := min(len(lines), end, start+maxLines-1)
	shown := []string{}
	for number := start; number <= last; number++ {
		shown = append(shown, fmt.Sprintf("%d\t%s", number, lines[number-1]))
	}
	return fmt.Sprintf("%s, lines %d to %d of %d\n%s", Shown(path), start, last, len(lines), strings.Join(shown, "\n")), nil
}

// grep gives an empty output if nothing matches.
func (s *Snapshot) grep(arguments ...string) ([]byte, error) {
	before := s.ctx
	within, cancel := context.WithTimeout(before, patience)
	defer cancel()
	s.ctx = within
	defer func() { s.ctx = before }()
	out, err := s.run(nil, []int{0, 1}, arguments...)
	if err != nil && before.Err() == nil && within.Err() != nil {
		return nil, &Error{"the search takes too long"}
	}
	return out, err
}

// Search for lines that match an extended regular expression. An empty path means all files.
func (s *Snapshot) Search(pattern, path string) (string, error) {
	arguments := []string{"-c", "core.quotePath=false", "grep", "-n", "-I", "-E", "-e", pattern, s.Head, "--"}
	if path != "" {
		arguments = append(arguments, ":(literal)"+path)
	}
	out, err := s.grep(arguments...)
	if err != nil {
		return "", err
	}
	hits := SplitLines(out)
	if len(hits) == 0 {
		return "no matches", nil
	}
	more := ""
	if len(hits) > maxHits {
		more = fmt.Sprintf("\n%d more matches", len(hits)-maxHits)
		hits = hits[:maxHits]
	}
	for i, hit := range hits {
		shown := []rune(strings.TrimPrefix(hit, s.Head+":"))
		hits[i] = string(shown[:min(len(shown), maxHit)])
	}
	return strings.Join(hits, "\n") + more, nil
}

// Hit is a line that contains a word.
type Hit struct {
	Path string
	Line int
	Text string
}

// Word gives every line that contains a whole word.
func (s *Snapshot) Word(name string) ([]Hit, error) {
	out, err := s.grep("grep", "-n", "-I", "-w", "-F", "-z", "-e", name, s.Head)
	if err != nil {
		return nil, err
	}
	var hits []Hit
	for line := range strings.SplitSeq(string(out), "\n") {
		parts := strings.SplitN(line, "\x00", 3)
		// A file name with a line break gives incomplete lines. They are left out.
		if len(parts) != 3 {
			continue
		}
		path, ok := strings.CutPrefix(parts[0], s.Head+":")
		number, err := strconv.Atoi(parts[1])
		if ok && err == nil {
			hits = append(hits, Hit{path, number, Decode([]byte(parts[2]))})
		}
	}
	return hits, nil
}

// List the files below a directory.
func (s *Snapshot) List(directory string) (string, error) {
	all, err := s.Names()
	if err != nil {
		return "", err
	}
	directory = strings.Trim(directory, "/")
	var names []string
	for _, name := range all {
		if directory == "" || name == directory || strings.HasPrefix(name, directory+"/") {
			names = append(names, Shown(name))
		}
	}
	if len(names) == 0 {
		return "no files", nil
	}
	if more := len(names) - maxNames; more > 0 {
		return strings.Join(names[:maxNames], "\n") + fmt.Sprintf("\n%d more files", more), nil
	}
	return strings.Join(names, "\n"), nil
}

// Folder for a repository that nobody else reads, and the function that removes it.
func Folder() (path string, remove func(), err error) {
	path, err = os.MkdirTemp("", "clawdigger-")
	return path, func() { _ = os.RemoveAll(path) }, err
}

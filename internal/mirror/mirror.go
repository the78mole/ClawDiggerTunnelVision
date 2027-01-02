// Package mirror keeps local copies of the repositories, only as git objects and never checked out.
package mirror

import (
	"bytes"
	"context"
	"encoding/base64"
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
	"sync"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
)

const (
	timeout  = 30 * time.Minute
	maxFile  = 1 << 20   // a file with settings or rules
	maxPack  = 512 << 20 // the sandbox holds it in its memory
	maxNames = 64 << 20  // of commits and objects
)

var commit = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// git does not need the other variables, above all no keys.
var variables = []string{"PATH", "HOME", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy", "SSL_CERT_FILE", "GIT_SSL_CAINFO"}

// Error means that git could not do its work.
type Error struct{ Text string }

func (e *Error) Error() string { return e.Text }

// Mirror has a folder for every repository.
type Mirror struct {
	folder string
	mutex  sync.Mutex
	busy   map[int64]*sync.Mutex // two fetches of the same repository would hold up each other
}

// New keeps the copies in a folder.
func New(folder string) *Mirror { return &Mirror{folder: folder, busy: map[int64]*sync.Mutex{}} }

// Repository is a copy.
type Repository struct{ folder string }

// Fetch gets commits with their history. The ID is that of the store, because somebody else can take over a name.
func (m *Mirror) Fetch(ctx context.Context, id int64, access platform.Access, commits ...string) (*Repository, error) {
	m.mutex.Lock()
	if m.busy[id] == nil {
		m.busy[id] = &sync.Mutex{}
	}
	own := m.busy[id]
	m.mutex.Unlock()
	own.Lock()
	defer own.Unlock()
	if strings.HasPrefix(access.Address, "-") || access.Address == "" {
		return nil, &Error{"this is no address of a repository"}
	}
	r := &Repository{filepath.Join(m.folder, strconv.FormatInt(id, 10)+".git")}
	if _, err := os.Stat(filepath.Join(r.folder, "HEAD")); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(r.folder, 0o700); err != nil {
			return nil, err
		}
		if _, err := r.git(ctx, "init", "-q", "--bare"); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	var missing []string
	for _, one := range commits {
		if !commit.MatchString(one) {
			return nil, &Error{"this is no commit"}
		}
		if wanted := "+" + one + ":refs/commits/" + one; !r.Has(ctx, one) && !slices.Contains(missing, wanted) {
			missing = append(missing, wanted)
		}
	}
	if len(missing) == 0 {
		return r, nil
	}
	// The token is neither in the arguments, which every process can see, nor in a file.
	login := base64.StdEncoding.EncodeToString([]byte(access.User + ":" + access.Token))
	secret := []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http." + access.Address + ".extraHeader",
		"GIT_CONFIG_VALUE_0=Authorization: Basic " + login}
	arguments := append([]string{"fetch", "-q", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", access.Address}, missing...)
	return r, r.run(ctx, secret, nil, io.Discard, arguments...)
}

// Has says whether a commit was fetched completely, with its history.
func (r *Repository) Has(ctx context.Context, name string) bool {
	_, err := r.git(ctx, "show-ref", "--verify", "--quiet", "refs/commits/"+name)
	return err == nil && commit.MatchString(name)
}

// MergeBase gives the newest common commit.
func (r *Repository) MergeBase(ctx context.Context, one, other string) (string, error) {
	found, err := r.bases(ctx, one, other)
	if err != nil {
		return "", err
	}
	return found[0], nil
}

// bases gives all of them. There are several after merges in both directions.
func (r *Repository) bases(ctx context.Context, one, other string) ([]string, error) {
	if !commit.MatchString(one) || !commit.MatchString(other) {
		return nil, &Error{"this is no commit"}
	}
	text, err := r.git(ctx, "merge-base", "--all", one, other)
	if err != nil {
		return nil, err
	}
	found := strings.Fields(text)
	if len(found) == 0 {
		return nil, &Error{"the commits have nothing in common"}
	}
	return found, nil
}

// File gives a regular file of a commit, and whether there is one.
func (r *Repository) File(ctx context.Context, name, path string) (content string, exists bool, err error) {
	if !commit.MatchString(name) {
		return "", false, &Error{"this is no commit"}
	}
	entry, err := r.git(ctx, "ls-tree", "-z", "--long", name, "--", ":(literal)"+path)
	if err != nil {
		return "", false, err
	}
	about, found, _ := strings.Cut(strings.TrimSuffix(entry, "\x00"), "\t")
	fields := strings.Fields(about) // mode, type, object, size
	if found != path || len(fields) != 4 || fields[0] != "100644" && fields[0] != "100755" {
		return "", false, nil // also a folder or a link
	}
	if size, err := strconv.Atoi(fields[3]); err != nil || size > maxFile {
		return "", false, &Error{path + " is too large"}
	}
	content, err = r.git(ctx, "cat-file", "blob", fields[2])
	return content, err == nil, err
}

// Pack writes what a review needs into a file without a name: the files of the commits, and of their history only the
// commits. Between since and base, git also needs the files of their common commits. Both can be empty, but since needs a base.
func (r *Repository) Pack(ctx context.Context, base, head, since string) (pack *os.File, size int64, err error) {
	whole := []string{head}
	if base != "" {
		whole = append(whole, base)
	}
	if since != "" {
		common, err := r.bases(ctx, since, base)
		if err != nil {
			return nil, 0, err
		}
		whole = append(append(whole, since), common...)
	}
	for _, one := range whole {
		if !commit.MatchString(one) {
			return nil, 0, &Error{"this is no commit"}
		}
	}
	history, err := r.git(ctx, append([]string{"rev-list"}, whole...)...)
	if err != nil {
		return nil, 0, err
	}
	objects, err := r.git(ctx, append([]string{"rev-list", "--objects", "--no-object-names", "--no-walk"}, whole...)...)
	if err != nil {
		return nil, 0, err
	}
	pack, err = os.CreateTemp(r.folder, "review-*.pack")
	if err != nil {
		return nil, 0, err
	}
	defer func() {
		if err != nil {
			_ = pack.Close()
			pack = nil
		}
	}()
	if err := os.Remove(pack.Name()); err != nil { // it is gone once nobody reads it any more
		return nil, 0, err
	}
	limited := &limit{to: pack, left: maxPack}
	if err := r.run(ctx, nil, strings.NewReader(history+objects), limited, "pack-objects", "-q", "--stdout"); err != nil {
		if limited.left < 0 {
			err = &Error{"the files of the commits are too large for a review"}
		}
		return nil, 0, err
	}
	_, err = pack.Seek(0, io.SeekStart)
	return pack, maxPack - limited.left, err
}

func (r *Repository) git(ctx context.Context, arguments ...string) (string, error) {
	var out bytes.Buffer
	err := r.run(ctx, nil, nil, &limit{to: &out, left: maxNames}, arguments...)
	return out.String(), err
}

func (r *Repository) run(ctx context.Context, extra []string, in io.Reader, out io.Writer, arguments ...string) error {
	within, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	command := exec.CommandContext(within, "git", append([]string{"-C", r.folder, "-c", "core.hooksPath=/dev/null"}, arguments...)...)
	command.Env = append([]string{"GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "LC_ALL=C"}, extra...)
	for _, name := range variables {
		if value, ok := os.LookupEnv(name); ok {
			command.Env = append(command.Env, name+"="+value)
		}
	}
	var problem bytes.Buffer
	command.Stdin, command.Stdout, command.Stderr = in, out, &limit{to: &problem, left: 64 << 10, drop: true}
	command.WaitDelay = 10 * time.Second
	err := command.Run()
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case within.Err() != nil:
		return &Error{fmt.Sprintf("git %s took longer than %s", arguments[0], timeout)}
	}
	text := strings.ToValidUTF8(strings.TrimSpace(problem.String()), "\uFFFD")
	if text == "" {
		text = err.Error()
	}
	if runes := []rune(text); len(runes) > 500 {
		text = string(runes[:500])
	}
	return &Error{"git " + arguments[0] + ": " + text}
}

// limit takes so many bytes. After that it drops the rest, or ends the program that writes.
type limit struct {
	to   io.Writer
	left int64
	drop bool
}

func (l *limit) Write(part []byte) (int, error) {
	if l.left -= int64(len(part)); l.left < 0 {
		if l.drop {
			return len(part), nil
		}
		return 0, errors.New("too much")
	}
	return l.to.Write(part)
}

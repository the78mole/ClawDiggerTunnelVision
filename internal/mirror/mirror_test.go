package mirror

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
)

// source is a repository on the platform.
type source struct {
	*testing.T
	folder string
}

func (s source) git(arguments ...string) string {
	s.Helper()
	command := exec.Command("git", append([]string{"-C", s.folder, "-c", "user.name=x", "-c", "user.email=x@example.com"}, arguments...)...)
	out, err := command.CombinedOutput()
	if err != nil {
		s.Fatal(arguments, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func (s source) commit(files map[string]string) string {
	s.Helper()
	for name, text := range files {
		path := filepath.Join(s.folder, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(text), 0o600)); err != nil {
			s.Fatal(err)
		}
	}
	s.git("add", "-A")
	s.git("commit", "-qm", "x", "--allow-empty")
	return s.git("rev-parse", "HEAD")
}

func begin(t *testing.T) (source, *Mirror, platform.Access) {
	t.Helper()
	s := source{t, t.TempDir()}
	s.git("init", "-q", "-b", "main")
	s.git("config", "uploadpack.allowAnySHA1InWant", "true")
	return s, New(filepath.Join(t.TempDir(), "copies")), platform.Access{Address: s.folder, User: "x", Token: "secret-token"}
}

func TestFetchAndPack(t *testing.T) {
	s, m, access := begin(t)
	ctx := t.Context()
	old := s.commit(map[string]string{"a": "old content\n", "gone": "never needed\n"})
	s.git("rm", "-q", "gone")
	base := s.commit(map[string]string{"a": "base\n"})
	s.git("switch", "-qc", "work")
	since := s.commit(map[string]string{"b": "first\n"})
	head := s.commit(map[string]string{"b": "second\n", "ä \n": "odd\n"})
	s.git("switch", "-q", "main")
	target := s.commit(map[string]string{"c": "later\n"})
	r, err := m.Fetch(ctx, 7, access, target, head)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Has(ctx, head) || r.Has(ctx, since) || r.Has(ctx, "main") || r.Has(ctx, strings.Repeat("0", 40)) {
		t.Error("only what was fetched as such is complete for sure")
	}
	if _, err := m.Fetch(ctx, 7, platform.Access{Address: "/nowhere"}, target, head); err != nil {
		t.Error("asks again for what is there", err)
	}
	if found, err := r.MergeBase(ctx, target, head); found != base || err != nil {
		t.Error(found, err)
	}
	if _, err := m.Fetch(ctx, 7, access, since); err != nil {
		t.Fatal(err)
	}
	pack, size, err := r.Pack(ctx, base, head, since)
	if err != nil {
		t.Fatal(err)
	}
	defer pack.Close()
	if left, _ := filepath.Glob(filepath.Join(r.folder, "*.pack")); len(left) != 0 {
		t.Error("the pack has a name", left)
	}
	var data bytes.Buffer
	if got, err := data.ReadFrom(pack); got != size || err != nil {
		t.Error(got, size, err)
	}
	sandbox := source{t, t.TempDir()}
	sandbox.git("init", "-q", "--bare")
	command := exec.Command("git", "-C", sandbox.folder, "index-pack", "--stdin")
	command.Stdin = &data
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if got := sandbox.git("rev-list", "--count", head); got != "4" {
		t.Error("the history is not complete", got)
	}
	if got := sandbox.git("show", head+":b"); got != "second" {
		t.Error(got)
	}
	if exec.Command("git", "-C", sandbox.folder, "cat-file", "-e", old+"^{tree}").Run() == nil {
		t.Error("the sandbox gets more than it needs")
	}
}

func TestFiles(t *testing.T) {
	s, m, access := begin(t)
	ctx := t.Context()
	if err := os.Symlink("/etc/passwd", filepath.Join(s.folder, "link")); err != nil {
		t.Fatal(err)
	}
	head := s.commit(map[string]string{"a.yml": "x: 1\n", "empty": "", "d/b": "y", "large": strings.Repeat("x", maxFile+1)})
	r, err := m.Fetch(ctx, 1, access, head)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{"a.yml": "x: 1\n", "empty": "", "d/b": "y"} {
		if got, exists, err := r.File(ctx, head, path); got != want || !exists || err != nil {
			t.Error(path, got, exists, err)
		}
	}
	for _, path := range []string{"none", "d", "link", "*", "../a.yml", "d/", ":(glob)**", "-x"} {
		if got, exists, _ := r.File(ctx, head, path); got != "" || exists {
			t.Error(path, got)
		}
	}
	if _, _, err := r.File(ctx, head, "large"); err == nil {
		t.Error("a file without a limit")
	}
}

func TestProblems(t *testing.T) {
	s, m, access := begin(t)
	ctx := t.Context()
	head := s.commit(map[string]string{"a": "x"})
	for _, name := range []string{"", "main", "--upload-pack=x", head[:39], head + ":a", strings.ToUpper(head)} {
		if _, err := m.Fetch(ctx, 1, access, name); err == nil {
			t.Errorf("%q is a commit", name)
		}
	}
	var failed *Error
	_, err := m.Fetch(ctx, 1, platform.Access{Address: "https://127.0.0.1:1/x.git", User: "x", Token: "secret-token"}, head)
	if !errors.As(err, &failed) || strings.Contains(err.Error(), "secret-token") {
		t.Error(err)
	}
	for _, address := range []string{"", "--upload-pack=touch /tmp/x"} {
		if _, err := m.Fetch(ctx, 1, platform.Access{Address: address}, head); err == nil {
			t.Errorf("%q is an address", address)
		}
	}
	r, err := m.Fetch(ctx, 1, access, head)
	if err != nil {
		t.Fatal(err)
	}
	s.git("switch", "-q", "--orphan", "other")
	other := s.commit(map[string]string{"z": "z"})
	if _, err := m.Fetch(ctx, 1, access, other); err != nil {
		t.Fatal(err)
	}
	if _, err := r.MergeBase(ctx, head, other); !errors.As(err, &failed) {
		t.Error(err)
	}
	ended, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := r.MergeBase(ended, head, head); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	if text, _ := os.ReadFile(filepath.Join(r.folder, "config")); strings.Contains(string(text), "secret") {
		t.Error("the token stands in a file")
	}
}

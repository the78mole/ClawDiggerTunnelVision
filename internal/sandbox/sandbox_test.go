package sandbox

// What needs a container of its own is in tests/sandbox.sh.
// @relation(REV-108, scope=file)

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func start(t *testing.T, r Runner) (string, chan error, context.CancelFunc) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "s")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ended := make(chan error, 1)
	go func() { ended <- r.Serve(ctx, listener) }()
	return path, ended, cancel
}

func ask(t *testing.T, path, request string) string {
	t.Helper()
	connection, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	_, _ = io.WriteString(connection, request)
	_ = connection.(*net.UnixConn).CloseWrite()
	answer, _ := io.ReadAll(connection)
	return string(answer)
}

func TestCleansBeforeItAnswers(t *testing.T) {
	var cleaned atomic.Int32
	r := Runner{Command: []string{"sh"}, Timeout: time.Second, Patience: time.Second, MaxRequest: 100, MaxAnswer: 20, Clean: func() error { cleaned.Add(1); return nil }}
	path, ended, cancel := start(t, r)
	ask(t, path, "echo 0")
	if cleaned.Load() != 2 {
		t.Error("not cleaned before the first job")
	}
	for request, want := range map[string]string{
		"echo 1":                 "1\n",
		"echo x":                 "no usable answer",
		"exit 3":                 "exit status 3",
		"sleep 5":                "stopped after 1s",
		"yes 1":                  "too long",
		strings.Repeat("#", 101): "the message is too long",
	} {
		before := cleaned.Load()
		if got := ask(t, path, request); !strings.Contains(got, want) {
			t.Errorf("%.20s: %s", request, got)
		}
		if len(request) < 100 && cleaned.Load() != before+1 {
			t.Errorf("%.20s: not cleaned", request)
		}
	}
	cancel()
	if err := <-ended; err != nil {
		t.Error(err)
	}
}

func TestStream(t *testing.T) {
	var cleaned atomic.Int32
	r := Runner{Command: []string{"sh"}, Timeout: 2 * time.Second, Stream: true, Clean: func() error {
		if cleaned.Load() > 0 { // after a job, an end of the connection that comes too early is there before the count
			time.Sleep(300 * time.Millisecond)
		}
		cleaned.Add(1)
		return nil
	}}
	path, _, _ := start(t, r)
	connection, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	answers := bufio.NewReader(connection)
	for _, one := range []string{"first", "second"} { // the command answers, and waits for more
		_, _ = io.WriteString(connection, "echo "+one+"\n")
		if line, err := answers.ReadString('\n'); line != one+"\n" || err != nil {
			t.Fatalf("%q %v", line, err)
		}
	}
	if cleaned.Load() != 1 {
		t.Error("cleaned during a job")
	}
	_, _ = io.WriteString(connection, "sleep 0.5; echo late; exit 3\n")
	if err := connection.(*net.UnixConn).CloseWrite(); err != nil { // nothing more to send, but the answer is still wanted
		t.Fatal(err)
	}
	if rest, _ := io.ReadAll(answers); string(rest) != "late\n" || cleaned.Load() != 2 {
		t.Errorf("the end of the connection comes before everything is clean: %q %d", rest, cleaned.Load())
	}
	// Other processes of a job can hold the connection open until they are ended by Clean, see tests/sandbox.sh.
	before := time.Now()
	if got := ask(t, path, "exec sleep 60"); got != "" || time.Since(before) > 20*time.Second {
		t.Error("no limit for the time of a job:", got)
	}
}

func TestStreamEndsWithTheConnection(t *testing.T) {
	cleaned := make(chan struct{}, 9)
	r := Runner{Command: []string{"sh"}, Timeout: time.Minute, Stream: true, Clean: func() error { cleaned <- struct{}{}; return nil }}
	path, _, _ := start(t, r)
	<-cleaned // at the start
	connection, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	// It reads nothing, so it does not notice by itself. What waits for it makes no difference.
	_, _ = io.WriteString(connection, "exec sleep 50\nmore\n")
	select {
	case <-cleaned:
		t.Fatal("ended too early")
	case <-time.After(500 * time.Millisecond):
	}
	_ = connection.Close()
	select {
	case <-cleaned:
	case <-time.After(5 * time.Second):
		t.Error("a job keeps its place although nobody waits for it")
	}
}

func TestEndsIfItCannotClean(t *testing.T) {
	cleaned := 0
	r := Runner{Command: []string{"sh"}, Timeout: time.Second, Patience: time.Second, MaxRequest: 100, MaxAnswer: 20, Clean: func() error {
		if cleaned++; cleaned > 1 {
			return errors.New("left")
		}
		return nil
	}}
	path, ended, _ := start(t, r)
	if got := ask(t, path, "echo 1"); got != "" {
		t.Error("answered without having cleaned:", got)
	}
	if err := <-ended; err == nil {
		t.Error("goes on")
	}
}

func TestNeverCleansOutsideOfAContainer(t *testing.T) {
	if os.Getpid() == 1 {
		t.Skip("is the first process")
	}
	if err := (&Container{}).Clean(); err == nil {
		t.Error("this would have ended all programs of the user")
	}
	folder := t.TempDir()
	if err := Restore(folder); err == nil {
		t.Error("this would have emptied any folder")
	}
}

func TestRestore(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "run")
	if err := errors.Join(os.MkdirAll(filepath.Join(folder, "checkers.sock", "x"), 0o700),
		os.Chmod(filepath.Join(folder, "checkers.sock"), 0), os.Chmod(folder, 0)); err != nil {
		t.Fatal(err)
	}
	if err := restore(folder); err != nil {
		t.Fatal(err)
	}
	if left, err := os.ReadDir(folder); err != nil || len(left) != 0 {
		t.Error(left, err)
	}
}

func TestEmpty(t *testing.T) {
	folder, outside := t.TempDir(), t.TempDir()
	kept := filepath.Join(outside, "kept")
	for _, err := range []error{
		os.WriteFile(kept, nil, 0o600),
		os.WriteFile(filepath.Join(folder, "kept"), nil, 0o600),
		os.MkdirAll(filepath.Join(folder, "a", "b"), 0o700),
		os.WriteFile(filepath.Join(folder, "a", "b", "c"), nil, 0o600),
		os.Symlink(outside, filepath.Join(folder, "link")),
		os.Symlink(outside, filepath.Join(folder, "a", "b", "link")),
		os.Chmod(filepath.Join(folder, "a", "b"), 0),
		os.Chmod(filepath.Join(folder, "a"), 0),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := empty(folder, "kept"); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(folder); len(left) != 1 || left[0].Name() != "kept" {
		t.Error(left)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Error("followed a link:", err)
	}
	if facts, _ := os.Stat(outside); facts.Mode().Perm() == 0 {
		t.Error("changed the rights behind a link")
	}
	if err := empty(filepath.Join(folder, "missing"), ""); err != nil {
		t.Error(err)
	}
}

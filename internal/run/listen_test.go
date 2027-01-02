package run

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestSocketIsPrivateAndReplaced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s")
	if err := os.WriteFile(path, nil, 0o666); err != nil {
		t.Fatal(err)
	}
	listener, err := ListenPrivate(path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if facts, err := os.Stat(path); err != nil || facts.Mode().Perm() != 0o600 || facts.Mode().Type() != os.ModeSocket {
		t.Error(facts.Mode(), err)
	}
	connection, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	connection.Close()
}

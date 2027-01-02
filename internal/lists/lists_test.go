package lists

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func archive(t *testing.T, names ...string) []byte {
	t.Helper()
	var out bytes.Buffer
	zipped := gzip.NewWriter(&out)
	files := tar.NewWriter(zipped)
	for _, name := range names {
		if err := files.WriteHeader(&tar.Header{Name: name, Size: 1, Mode: 0o600, Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = files.Write([]byte("x"))
	}
	_ = files.Close()
	_ = zipped.Close()
	return out.Bytes()
}

// @relation(REV-079, scope=function)
func TestRefresh(t *testing.T) {
	status, body, marks := 200, archive(t, "db/crates/a/RUSTSEC-1.md"), []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mark := r.Header.Get("If-None-Match")
		marks = append(marks, mark)
		if status == 200 && mark == `"1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"1"`)
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	defer server.Close()
	folder := t.TempDir()
	l := &Lists{Folder: folder, Client: server.Client(), Sources: map[string]Source{"rustsec": {server.URL, 1000, checkRustSec}}}
	refresh := func(want string, fails bool) {
		t.Helper()
		if got, err := l.Refresh(t.Context(), "rustsec"); got != want || (err != nil) != fails {
			t.Errorf("%q %v", got, err)
		}
	}
	status = 500
	refresh("", true) // there is no list at all
	status = 200
	refresh("", false)
	refresh("", false)
	if len(marks) != 3 || marks[1] != "" || marks[2] != `"1"` {
		t.Errorf("%q", marks)
	}
	good, err := os.ReadFile(filepath.Join(folder, "rustsec", "list"))
	if err != nil || !bytes.Equal(good, body) {
		t.Error(err)
	}
	old := time.Date(2026, 12, 24, 1, 0, 0, 0, time.UTC)
	_ = os.Chtimes(filepath.Join(folder, "rustsec", "list"), old, old)
	_ = os.WriteFile(filepath.Join(folder, "rustsec", "etag"), []byte(`"0"`), 0o600)
	for _, bad := range [][]byte{nil, []byte("<html>"), archive(t), archive(t, "db/README.md"), archive(t, "db/crates/a.txt"), body[:40], bytes.Repeat([]byte("x"), 1001)} {
		body = bad
		refresh("2026-12-24", false) // the last good one stays
	}
	if now, _ := os.ReadFile(filepath.Join(folder, "rustsec", "list")); !bytes.Equal(now, good) {
		t.Error("a bad list has replaced the good one")
	}
	if _, err := l.Refresh(t.Context(), "../rustsec"); err == nil {
		t.Error("an unknown list")
	}
}

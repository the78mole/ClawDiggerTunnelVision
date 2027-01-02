// Package lists fetches published lists that analysers compare with, for example of known vulnerabilities.
//
// The container of the analysers has no network. So the lists go into a folder that both see, with a folder of its own for
// every tool: <lists>/<tool>/list. A list is only asked for when a review needs it, and only sent if it has changed since
// the last time (ETag). The request says nothing about the repository.
//
// @relation(REV-079, scope=file)
package lists

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Source of a list.
type Source struct {
	Address string
	Limit   int64                   // in bytes
	Check   func(data []byte) error // whether this is such a list. Otherwise the last good one stays
}

// Sources by the name of the folder, which an analyser knows.
var Sources = map[string]Source{
	// 0.7 MB at the end of 2026
	"rustsec": {"https://codeload.github.com/rustsec/advisory-db/tar.gz/refs/heads/main", 20_000_000, checkRustSec},
}

// Lists in a folder.
type Lists struct {
	Folder  string
	Client  *http.Client
	Sources map[string]Source
	mutex   sync.Mutex // two reviews can need the same list
}

// Refresh fetches a list if there is a newer one. Gives the day of the last copy if that did not work, otherwise an empty
// text. An error means that there is no list at all.
func (l *Lists) Refresh(ctx context.Context, name string) (string, error) {
	source, known := l.Sources[name]
	if !known {
		return "", errors.New("no such list")
	}
	l.mutex.Lock()
	defer l.mutex.Unlock()
	folder := filepath.Join(l.Folder, name)
	target, mark := filepath.Join(folder, "list"), filepath.Join(folder, "etag")
	failed := l.update(ctx, source, folder, target, mark)
	if failed == nil {
		return "", nil
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	about, err := os.Stat(target)
	if err != nil {
		return "", failed
	}
	slog.Warn("the last copy of a list has to do", "list", name, "error", failed)
	return about.ModTime().UTC().Format(time.DateOnly), nil
}

func (l *Lists) update(ctx context.Context, source Source, folder, target, mark string) error {
	within, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	request, err := http.NewRequestWithContext(within, http.MethodGet, source.Address, http.NoBody)
	if err != nil {
		return err
	}
	if before, err := os.ReadFile(mark); err == nil {
		if about, err := os.Stat(target); err == nil && about.Mode().IsRegular() {
			request.Header.Set("If-None-Match", string(before))
		}
	}
	answer, err := l.Client.Do(request)
	if err != nil {
		return fmt.Errorf("no list: %w", err)
	}
	defer answer.Body.Close()
	if answer.StatusCode == http.StatusNotModified {
		return nil
	}
	if answer.StatusCode != http.StatusOK {
		return fmt.Errorf("no list, the server answers %d", answer.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(answer.Body, source.Limit+1))
	if err != nil {
		return fmt.Errorf("no list: %w", err)
	}
	if int64(len(data)) > source.Limit {
		return errors.New("the list is too large")
	}
	if err := source.Check(data); err != nil {
		return err
	}
	if err := os.MkdirAll(folder, 0o755); err != nil { //nolint:gosec // the analysers run as another user
		return err
	}
	if err := os.Remove(mark); err != nil && !errors.Is(err, os.ErrNotExist) { // it must never belong to another list
		return err
	}
	// An analyser that reads the old one goes on with it.
	fresh := filepath.Join(folder, "new")
	if err := os.WriteFile(fresh, data, 0o644); err != nil { //nolint:gosec // as above
		return err
	}
	if err := os.Rename(fresh, target); err != nil {
		return err
	}
	return os.WriteFile(mark, []byte(answer.Header.Get("ETag")), 0o600)
}

const maxUnpacked = 200_000_000

// checkRustSec only makes sure that there are entries. The container of the analysers reads them.
func checkRustSec(data []byte) error {
	unzipped, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("the list cannot be read: %w", err)
	}
	size, entries := int64(0), 0
	for archive := tar.NewReader(io.LimitReader(unzipped, maxUnpacked)); ; {
		next, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return fmt.Errorf("the list cannot be read: %w", err)
		}
		if size += next.Size; size > maxUnpacked {
			return errors.New("the list is too large")
		}
		parts := strings.Split(next.Name, "/")
		if next.Typeflag == tar.TypeReg && len(parts) > 2 && parts[1] == "crates" && strings.HasSuffix(next.Name, ".md") {
			entries++
		}
	}
	if entries == 0 {
		return errors.New("the list is empty")
	}
	return nil
}

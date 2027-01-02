// Package wake has the notes about repositories that a webhook has named. The receiver writes them, and the service takes
// them away. So the receiver, which the internet can reach, needs no access to the database, and many webhooks at once
// become one look.
//
// @relation(REV-002, REV-022, REV-123, scope=file)
package wake

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/repository"
)

// Folder holds one empty file per repository.
type Folder string

// Name leaves a note. The caller has checked the name with repository.Valid.
func (f Folder) Name(name string) error {
	file, err := os.OpenFile(f.note(name), os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	return file.Close()
}

// Take says whether a webhook has named the repository since the last time.
func (f Folder) Take(name string) (bool, error) {
	// First a look, because on a read-only folder every attempt to remove it fails.
	if _, err := os.Lstat(f.note(name)); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if err := os.Remove(f.note(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	return true, nil
}

// DropOthers takes away the notes of repositories in which the service is not active. The receiver does not know which.
func (f Folder) DropOthers(active []string) error {
	files, err := os.ReadDir(string(f))
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, name := range active {
		known[repository.FileName(name)] = true
	}
	for _, file := range files {
		if known[file.Name()] {
			continue
		}
		if err := os.Remove(filepath.Join(string(f), file.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (f Folder) note(name string) string { return filepath.Join(string(f), repository.FileName(name)) }

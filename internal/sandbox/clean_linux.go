package sandbox

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const prSetDumpable = 4 // PR_SET_DUMPABLE, see prctl(2)

// Protect keeps the jobs, which run as the same user, from reading or changing the memory of this process.
func Protect() error {
	if _, _, errno := syscall.RawSyscall(syscall.SYS_PRCTL, prSetDumpable, 0, 0); errno != 0 {
		return fmt.Errorf("prctl: %w", errno)
	}
	return nil
}

// Restore empties the folder of the socket before it is used, and makes it usable again.
func Restore(folder string) error {
	if os.Getpid() != 1 {
		return errOutside
	}
	return restore(folder)
}

func restore(folder string) error {
	if err := os.Chmod(folder, 0o755); err != nil {
		return err
	}
	return empty(folder, "")
}

var errOutside = errors.New("this program only works as the first process of a container")

// Container cleans the container of which this process is the first one.
type Container struct {
	Folders []string // everything that can be written, apart from the folder of the socket
	Socket  string   // alone in a folder of its own
	socket  os.FileInfo
}

// Remember the socket that belongs to this process.
func (c *Container) Remember() (err error) {
	c.socket, err = os.Lstat(c.Socket)
	return err
}

// Clean ends all other processes and empties the folders.
func (c *Container) Clean() error {
	// Anywhere else, this would end all programs of the user.
	if os.Getpid() != 1 {
		return errOutside
	}
	if err := endOthers(); err != nil {
		return err
	}
	for _, folder := range c.Folders {
		if err := empty(folder, ""); err != nil {
			return err
		}
	}
	if err := empty(filepath.Dir(c.Socket), filepath.Base(c.Socket)); err != nil {
		return err
	}
	// A job could have put its own socket there, and would get the next job.
	if now, err := os.Lstat(c.Socket); err != nil || !os.SameFile(c.socket, now) {
		return errors.New("the socket was replaced")
	}
	return nil
}

// endOthers relies on the kernel: kill(-1) reaches every process but the first one, and none of them can start
// another one once the signal is there. They become children of this process, which then collects them.
func endOthers() error {
	until := time.Now().Add(10 * time.Second)
	for {
		if err := syscall.Kill(-1, syscall.SIGKILL); errors.Is(err, syscall.ESRCH) {
			return nil // there is no other process
		} else if err != nil {
			return fmt.Errorf("the processes of a job cannot be ended: %w", err)
		}
		for {
			if pid, err := syscall.Wait4(-1, nil, syscall.WNOHANG, nil); pid <= 0 && !errors.Is(err, syscall.EINTR) {
				break
			}
		}
		if time.Now().After(until) {
			return errors.New("processes of a job are still there")
		}
		time.Sleep(time.Millisecond)
	}
}

// empty removes everything but the entry with the name keep.
func empty(folder, keep string) error {
	entries, err := os.ReadDir(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() == keep {
			continue
		}
		path := filepath.Join(folder, entry.Name())
		if os.RemoveAll(path) == nil {
			continue
		}
		// A job can take the rights to its folders away. WalkDir does not follow links.
		_ = filepath.WalkDir(path, func(inner string, one fs.DirEntry, _ error) error {
			if one != nil && one.IsDir() {
				_ = os.Chmod(inner, 0o700)
			}
			return nil
		})
		if err := os.RemoveAll(path); err != nil {
			return err
		}
	}
	return nil
}

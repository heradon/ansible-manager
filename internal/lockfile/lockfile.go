// Package lockfile prevents two application instances from using the same data
// directory and gives the restore command a reliable "stopped" signal.
package lockfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Lock struct {
	Path string
	pid  int
}

func Acquire(dataDir string) (*Lock, error) {
	path := filepath.Join(dataDir, ".lock")
	for attempt := 0; attempt < 3; attempt++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			pid := os.Getpid()
			if _, err := fmt.Fprintf(f, "%d\n", pid); err != nil {
				f.Close()
				os.Remove(path)
				return nil, err
			}
			f.Close()
			return &Lock{Path: path, pid: pid}, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		raw, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil, errors.New("another ansible-manager instance appears to be running")
		}
		fields := strings.Fields(string(raw))
		if len(fields) > 0 {
			pid, _ := strconv.Atoi(fields[0])
			if pid > 1 && processAlive(pid) {
				return nil, fmt.Errorf("another ansible-manager instance is running with PID %d", pid)
			}
		}
		// Stale lock from a crashed instance.
		_ = os.Remove(path)
	}
	return nil, errors.New("could not acquire the data directory lock")
}

func (l *Lock) Release() {
	if l == nil {
		return
	}
	raw, err := os.ReadFile(l.Path)
	if err == nil {
		fields := strings.Fields(string(raw))
		if len(fields) > 0 {
			if pid, _ := strconv.Atoi(fields[0]); pid != l.pid {
				return
			}
		}
	}
	_ = os.Remove(l.Path)
}

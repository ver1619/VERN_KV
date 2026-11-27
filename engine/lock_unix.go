//go:build !windows

// Cross-process advisory directory file lock on Unix/macOS preventing concurrent multi-process corruption.
package engine

import (
	"io"
	"os"
	"syscall"
)

func acquireFileLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	lock := &syscall.Flock_t{
		Type:   syscall.F_WRLCK,
		Whence: io.SeekStart,
		Start:  0,
		Len:    0,
	}
	// F_SETLK enforces mutual exclusion across OS processes (e.g., vernkv-server vs vernkv-cli)
	// while remaining compatible with in-process crash-simulation tests that reopen without Close().
	if err := syscall.FcntlFlock(f.Fd(), syscall.F_SETLK, lock); err != nil {
		_ = f.Close()
		return nil, ErrDBLocked
	}
	return f, nil
}

func releaseFileLock(f *os.File) error {
	if f == nil {
		return nil
	}
	lock := &syscall.Flock_t{
		Type:   syscall.F_UNLCK,
		Whence: io.SeekStart,
		Start:  0,
		Len:    0,
	}
	_ = syscall.FcntlFlock(f.Fd(), syscall.F_SETLK, lock)
	return f.Close()
}

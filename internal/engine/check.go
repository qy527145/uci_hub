package engine

import (
	"errors"
	"os"
	"runtime"
)

// ErrNotExecutable is returned for a file the current OS cannot start as a
// program. Callers wrap it with their own context.
var ErrNotExecutable = errors.New("not executable")

// CheckPath reports whether path names a regular file that this OS can launch
// as an engine. A missing path returns the underlying stat error.
func CheckPath(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	return CheckMode(runtime.GOOS, info.IsDir(), info.Mode())
}

// CheckMode is the platform rule behind CheckPath. goos is a parameter so the
// Windows branch is testable from any host.
func CheckMode(goos string, isDir bool, mode os.FileMode) error {
	if isDir {
		return errors.New("is a directory")
	}
	if goos == "windows" {
		// Windows has no execute permission bit: os.Stat reports 0666 (0444 for
		// read-only), so a POSIX mode test would reject every engine there. The
		// file extension and CreateProcess decide runnability; a wrong guess
		// surfaces as a clear error when the engine is started.
		return nil
	}
	if mode.Perm()&0o111 == 0 {
		return ErrNotExecutable
	}
	return nil
}

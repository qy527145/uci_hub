package engine_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"uci_hub/internal/engine"
	"uci_hub/internal/testutil"
	"uci_hub/internal/uci"
)

func TestCheckPathRejectsMissingAndDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := engine.CheckPath(filepath.Join(dir, "nope")); err == nil {
		t.Fatal("missing path accepted")
	} else if errors.Is(err, engine.ErrNotExecutable) {
		t.Fatalf("missing path reported as %v, want stat error", err)
	}

	if err := engine.CheckPath(dir); err == nil {
		t.Fatal("directory accepted")
	} else if err.Error() != "is a directory" {
		t.Fatalf("directory error = %v, want %q", err, "is a directory")
	}
}

func TestCheckPathHonorsExecBit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows has no execute permission bit")
	}
	dir := t.TempDir()
	plain := filepath.Join(dir, "engine")
	if err := os.WriteFile(plain, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := engine.CheckPath(plain); !errors.Is(err, engine.ErrNotExecutable) {
		t.Fatalf("0644 file = %v, want ErrNotExecutable", err)
	}
	if err := os.Chmod(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := engine.CheckPath(plain); err != nil {
		t.Fatalf("0755 file: %v", err)
	}
}

func TestCheckModeWindowsIgnoresPermBits(t *testing.T) {
	// Regression: os.Stat on Windows reports 0666/0444 for every file, so the
	// POSIX exec-bit test rejected every engine with "not executable".
	for _, mode := range []os.FileMode{0o444, 0o666, 0o644} {
		if err := engine.CheckMode("windows", false, mode); err != nil {
			t.Fatalf("windows mode %v: %v", mode, err)
		}
	}
	if err := engine.CheckMode("windows", true, 0o666); err == nil {
		t.Fatal("windows directory accepted")
	}
	if err := engine.CheckMode("linux", false, 0o644); !errors.Is(err, engine.ErrNotExecutable) {
		t.Fatalf("linux mode 0644 = %v, want ErrNotExecutable", err)
	}
}

// A relative path is a filesystem path, not a PATH lookup. Go's exec.Command
// sends a bare name like "pikafish" through LookPath, which ignores the
// working directory, so the engine passed validation and then failed to start.
func TestStartAcceptsRelativePath(t *testing.T) {
	dir := t.TempDir()
	data, err := os.ReadFile(testutil.FakeEngine(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fakefish"), data, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)

	e, err := engine.Start(engine.Config{Path: "fakefish"})
	if err != nil {
		t.Fatalf("Start with relative path: %v", err)
	}
	defer e.Close()
	if err := e.Send("uci"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if line, ok := testutil.WaitLine(e.Lines(), 3*time.Second, uci.IsUCIOK); !ok {
		t.Fatalf("no uciok, got %q", line)
	}
}

func TestStartAcceptsDottedRelativePath(t *testing.T) {
	dir := t.TempDir()
	data, err := os.ReadFile(testutil.FakeEngine(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "engines"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "engines", "fakefish"), data, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)

	e, err := engine.Start(engine.Config{Path: filepath.Join("engines", "fakefish")})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer e.Close()
}

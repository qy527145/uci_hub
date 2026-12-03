package config

import (
	"os"
	"path/filepath"
	"testing"
)

// withExecutable points the default-config lookup at a fake binary so the test
// never depends on where the test binary itself lives.
func withExecutable(t *testing.T, exe string) {
	t.Helper()
	old := executablePath
	executablePath = func() (string, error) { return exe, nil }
	t.Cleanup(func() { executablePath = old })
}

// isolateHome keeps the legacy user config dir inside the test's temp dir.
func isolateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	return home
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestDefaultConfigPathNextToBinary(t *testing.T) {
	isolateHome(t)
	dir := t.TempDir()
	withExecutable(t, filepath.Join(dir, "uci_shell"))

	got, err := DefaultShellConfigPath()
	if err != nil {
		t.Fatalf("DefaultShellConfigPath: %v", err)
	}
	if want := filepath.Join(dir, "shell.toml"); got != want {
		t.Fatalf("shell config = %q, want %q", got, want)
	}
	got, err = DefaultGatewayConfigPath()
	if err != nil {
		t.Fatalf("DefaultGatewayConfigPath: %v", err)
	}
	if want := filepath.Join(dir, "gateway.toml"); got != want {
		t.Fatalf("gateway config = %q, want %q", got, want)
	}
}

func TestExecutableDirResolvesSymlink(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real", "uci_shell")
	writeFile(t, real, "")
	link := filepath.Join(dir, "bin", "uci_shell")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	withExecutable(t, link)
	// t.TempDir() may itself sit behind a symlink (/var -> /private/var on
	// macOS), and ExecutableDir resolves those too.
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("eval symlinks: %v", err)
	}
	if got, want := ExecutableDir(), filepath.Join(resolved, "real"); got != want {
		t.Fatalf("ExecutableDir = %q, want %q", got, want)
	}
}

func TestResolveConfigOrder(t *testing.T) {
	isolateHome(t)
	dir := t.TempDir()
	withExecutable(t, filepath.Join(dir, "uci_shell"))
	legacy, err := legacyConfigPath("shell.toml")
	if err != nil {
		t.Fatalf("legacyConfigPath: %v", err)
	}

	// Nothing on disk: defaults only.
	if got := ResolveShellConfig(""); got != "" {
		t.Fatalf("no config resolved to %q", got)
	}

	// Only the legacy file exists: it is still honoured.
	writeFile(t, legacy, "addr = \"old:11717\"\n")
	if got := ResolveShellConfig(""); got != legacy {
		t.Fatalf("legacy = %q, want %q", got, legacy)
	}

	// The file beside the binary wins over the legacy one.
	beside := filepath.Join(dir, "shell.toml")
	writeFile(t, beside, "addr = \"new:11717\"\n")
	if got := ResolveShellConfig(""); got != beside {
		t.Fatalf("beside = %q, want %q", got, beside)
	}

	// Explicit --config still beats both.
	explicit := filepath.Join(t.TempDir(), "custom.toml")
	if got := ResolveShellConfig(explicit); got != explicit {
		t.Fatalf("explicit = %q", got)
	}

	// The gateway follows the same order.
	gwBeside := filepath.Join(dir, "gateway.toml")
	writeFile(t, gwBeside, "listen = \"0.0.0.0:11717\"\n")
	if got := ResolveGatewayConfig(""); got != gwBeside {
		t.Fatalf("gateway beside = %q, want %q", got, gwBeside)
	}
}

// TestDefaultStatePathFollowsConfig pins the state file beside the config, so a
// binary-local install keeps both in the same directory.
func TestDefaultStatePathFollowsConfig(t *testing.T) {
	dir := t.TempDir()
	withExecutable(t, filepath.Join(dir, "uci_gateway"))
	cfgPath, err := DefaultGatewayConfigPath()
	if err != nil {
		t.Fatalf("DefaultGatewayConfigPath: %v", err)
	}
	if got, want := DefaultStatePath(cfgPath), filepath.Join(dir, "gateway-state.json"); got != want {
		t.Fatalf("state = %q, want %q", got, want)
	}
}

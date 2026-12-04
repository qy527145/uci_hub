package gateway

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseShellName(t *testing.T) {
	cases := []struct {
		name, osName, arch string
		ok                 bool
	}{
		{"uci_shell-linux-amd64", "linux", "amd64", true},
		{"uci_shell-darwin-arm64", "darwin", "arm64", true},
		{"uci_shell-windows-amd64.exe", "windows", "amd64", true},
		{"uci_shell", "", "", false},
		{"uci_shell-linux", "", "", false},
		{"uci_shell-", "", "", false},
		{"uci_gateway-linux-amd64", "", "", false},
	}
	for _, c := range cases {
		gotOS, gotArch, ok := parseShellName(c.name)
		if ok != c.ok || gotOS != c.osName || gotArch != c.arch {
			t.Errorf("parseShellName(%q) = %q, %q, %v; want %q, %q, %v",
				c.name, gotOS, gotArch, ok, c.osName, c.arch, c.ok)
		}
	}
}

func TestListDownloads(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("UCI_HUB_DOWNLOADS", dir)
	for _, name := range []string{
		"uci_shell-windows-amd64.exe",
		"uci_shell-linux-amd64",
		"uci_shell-darwin-arm64",
		"uci_gateway-linux-amd64",
		"README.txt",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("bin"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := listDownloads()
	var names []string
	for _, d := range got {
		names = append(names, d.Name)
		if d.Size != 3 {
			t.Errorf("%s size = %d, want 3", d.Name, d.Size)
		}
	}
	want := []string{"uci_shell-linux-amd64", "uci_shell-darwin-arm64", "uci_shell-windows-amd64.exe"}
	if len(names) != len(want) {
		t.Fatalf("downloads = %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("downloads = %v, want %v", names, want)
		}
	}
}

func TestListDownloadsMissingDir(t *testing.T) {
	t.Setenv("UCI_HUB_DOWNLOADS", filepath.Join(t.TempDir(), "nope"))
	if got := listDownloads(); len(got) != 0 {
		t.Fatalf("downloads = %+v, want empty", got)
	}
}

package discovery

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SpIvanM/quota-wake/internal/config"
)

type fakeFS struct {
	files map[string]string // path -> content (or "exec" / "file")
	dirs  map[string][]string
}

func newFakeFS() *fakeFS {
	return &fakeFS{
		files: map[string]string{},
		dirs:  map[string][]string{},
	}
}

func (f *fakeFS) Exists(path string) bool {
	if _, ok := f.files[path]; ok {
		return true
	}
	_, ok := f.dirs[path]
	return ok
}

func (f *fakeFS) IsExecutable(path string) bool {
	v, ok := f.files[path]
	return ok && v == "exec"
}

func (f *fakeFS) IsDir(path string) bool {
	_, ok := f.dirs[path]
	return ok
}

func (f *fakeFS) ReadDir(path string) ([]string, error) {
	entries, ok := f.dirs[path]
	if !ok {
		return nil, os.ErrNotExist
	}
	return entries, nil
}

func (f *fakeFS) ReadFile(path string) ([]byte, error) {
	v, ok := f.files[path]
	if !ok {
		return nil, os.ErrNotExist
	}
	return []byte(v), nil
}

func TestScanLinuxWSLAndDeduplication(t *testing.T) {
	fs := newFakeFS()
	home := "/home/ivanm"

	// Local binaries
	fs.files[filepath.Join(home, ".local/bin/agy")] = "exec"
	fs.files[filepath.Join(home, ".local/bin/agy-0")] = "exec"
	fs.files[filepath.Join(home, ".local/bin/agy-6")] = "exec"
	fs.files["/usr/local/bin/agy"] = "exec" // duplicate of local agy (same wrapper/binary name)
	fs.dirs[filepath.Join(home, ".agy-profiles")] = []string{"0", "1", "6"}
	fs.dirs[filepath.Join(home, ".agy-profiles/0")] = nil
	fs.dirs[filepath.Join(home, ".agy-profiles/1")] = nil // no wrapper -> should emit profile target
	fs.dirs[filepath.Join(home, ".agy-profiles/6")] = nil // covered by agy-6 wrapper -> deduped!

	// Other WSL user `h`
	fs.dirs["/home"] = []string{"ivanm", "h", "empty"}
	fs.files["/home/h/.local/bin/agy"] = "exec"
	fs.files["/home/h/.local/bin/agy-2"] = "exec"
	fs.files["/home/h/.local/bin/codex"] = "exec"
	fs.dirs["/home/h/.agy-profiles"] = []string{"2"}
	fs.dirs["/home/h/.agy-profiles/2"] = nil

	// WSL Windows host bridge
	fs.dirs["/mnt/c/Users"] = []string{"Public", "Default", "ivanm"}
	fs.files["/mnt/c/Users/ivanm/AppData/Roaming/npm/codex.cmd"] = "exec"
	fs.files["/mnt/c/Users/ivanm/.local/bin/agy.cmd"] = "exec"

	opts := Options{
		GOOS:        "linux",
		IsWSL:       true,
		CurrentUser: "ivanm",
		HomeDir:     home,
		FS:          fs,
		LookPath: func(bin string) (string, error) {
			switch bin {
			case "agy":
				return filepath.Join(home, ".local/bin/agy"), nil
			case "codex":
				return "/usr/local/bin/codex", nil
			default:
				return "", os.ErrNotExist
			}
		},
	}

	targets, err := Scan(context.Background(), opts)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}

	byID := map[string]config.TargetConfig{}
	for _, tgt := range targets {
		if _, dup := byID[tgt.ID]; dup {
			t.Fatalf("duplicate target ID %q in %+v", tgt.ID, targets)
		}
		byID[tgt.ID] = tgt
	}

	// Ensure wrapper agy-0 and agy-6 are present and NOT duplicated as agy-profile-0 / agy-profile-6
	if _, ok := byID["agy-0"]; !ok {
		t.Errorf("missing agy-0, got %+v", keys(byID))
	}
	if _, ok := byID["agy-profile-0"]; ok {
		t.Errorf("agy-profile-0 should be deduped with agy-0, got %+v", keys(byID))
	}
	if _, ok := byID["agy-6"]; !ok {
		t.Errorf("missing agy-6, got %+v", keys(byID))
	}
	if _, ok := byID["agy-profile-6"]; ok {
		t.Errorf("agy-profile-6 should be deduped with agy-6, got %+v", keys(byID))
	}
	// Profile 1 has no wrapper, so it should be emitted with Home set
	p1, ok := byID["agy-profile-1"]
	if !ok {
		t.Errorf("missing agy-profile-1, got %+v", keys(byID))
	} else if p1.Home != filepath.Join(home, ".agy-profiles/1") {
		t.Errorf("agy-profile-1 Home = %q", p1.Home)
	}

	// Local codex present
	if c, ok := byID["codex"]; !ok || c.Env != config.EnvLocal {
		t.Errorf("missing/invalid local codex: %+v (keys=%v)", c, keys(byID))
	}

	// Sudo user h targets
	if hAgy, ok := byID["agy-h"]; !ok || hAgy.Env != config.EnvSudo || hAgy.User != "h" {
		t.Errorf("missing/invalid agy-h: %+v (keys=%v)", hAgy, keys(byID))
	}
	if hAgy2, ok := byID["agy-2-h"]; !ok || hAgy2.Env != config.EnvSudo || hAgy2.User != "h" {
		t.Errorf("missing/invalid agy-2-h: %+v (keys=%v)", hAgy2, keys(byID))
	}
	if hCodex, ok := byID["codex-h"]; !ok || hCodex.Env != config.EnvSudo || hCodex.User != "h" {
		t.Errorf("missing/invalid codex-h: %+v (keys=%v)", hCodex, keys(byID))
	}

	// Windows bridge targets
	foundWinCodex := false
	foundWinAgy := false
	for _, tgt := range targets {
		if tgt.Env == config.EnvWindows && tgt.Provider == config.ProviderCodex && strings.Contains(tgt.Binary, "codex.cmd") {
			foundWinCodex = true
		}
		if tgt.Env == config.EnvWindows && tgt.Provider == config.ProviderAgy && strings.Contains(tgt.Binary, "agy.cmd") {
			foundWinAgy = true
		}
	}
	// Test that WSL interop shim under /mnt/c/ is NOT emitted as local codex.
	optsWSLShim := Options{
		GOOS:        "linux",
		IsWSL:       true,
		IsWSLSet:    true,
		CurrentUser: "ivanm",
		HomeDir:     home,
		FS:          newFakeFS(),
		LookPath: func(bin string) (string, error) {
			if bin == "codex" {
				return "/mnt/c/Users/ivanm/AppData/Roaming/npm/codex", nil
			}
			return "", os.ErrNotExist
		},
	}
	shimTargets, err := Scan(context.Background(), optsWSLShim)
	if err != nil {
		t.Fatalf("Scan wsl shim: %v", err)
	}
	for _, tgt := range shimTargets {
		if tgt.Env == config.EnvLocal && tgt.Provider == config.ProviderCodex {
			t.Fatalf("WSL /mnt/c codex shim should not be emitted as local target: %+v", tgt)
		}
	}

	if !foundWinCodex || !foundWinAgy {
		t.Errorf("expected windows bridge targets (codex=%v agy=%v), got %+v", foundWinCodex, foundWinAgy, keys(byID))
	}
}

func TestScanWindowsWithWSLBridge(t *testing.T) {
	opts := Options{
		GOOS:        "windows",
		CurrentUser: "ivanm",
		HomeDir:     `C:\Users\ivanm`,
		FS:          newFakeFS(),
		LookPath: func(bin string) (string, error) {
			switch bin {
			case "agy.cmd":
				return `C:\Users\ivanm\.local\bin\agy.cmd`, nil
			case "codex.cmd":
				return `C:\Users\ivanm\AppData\Roaming\npm\codex.cmd`, nil
			default:
				return "", os.ErrNotExist
			}
		},
		ListWSLDistros: func(context.Context) ([]string, error) {
			return []string{"Ubuntu"}, nil
		},
		ProbeWSLUsers: func(_ context.Context, distro string) ([]WSLUserProbe, error) {
			if distro != "Ubuntu" {
				return nil, nil
			}
			return []WSLUserProbe{
				{User: "ivanm", Binaries: []string{"/home/ivanm/.local/bin/agy", "/home/ivanm/.local/bin/agy-0", "/home/ivanm/.local/bin/codex"}},
				{User: "h", Binaries: []string{"/home/h/.local/bin/agy"}},
			}, nil
		},
	}

	targets, err := Scan(context.Background(), opts)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}

	var hasWinAgy, hasWinCodex, hasWSLIvanm, hasWSLH bool
	for _, tgt := range targets {
		switch {
		case tgt.Env == config.EnvLocal && tgt.Provider == config.ProviderAgy:
			hasWinAgy = true
		case tgt.Env == config.EnvLocal && tgt.Provider == config.ProviderCodex:
			hasWinCodex = true
		case tgt.Env == config.EnvWSL && tgt.Distro == "Ubuntu" && tgt.User == "ivanm" && tgt.Provider == config.ProviderCodex:
			hasWSLIvanm = true
		case tgt.Env == config.EnvWSL && tgt.Distro == "Ubuntu" && tgt.User == "h" && tgt.Provider == config.ProviderAgy:
			hasWSLH = true
		}
	}
	if !hasWinAgy || !hasWinCodex || !hasWSLIvanm || !hasWSLH {
		t.Fatalf("missing expected windows/wsl targets: winAgy=%v winCodex=%v wslIvanm=%v wslH=%v got=%+v",
			hasWinAgy, hasWinCodex, hasWSLIvanm, hasWSLH, targets)
	}
}

func TestDeduplicateTargets(t *testing.T) {
	in := []config.TargetConfig{
		{ID: "agy", Provider: config.ProviderAgy, Env: config.EnvLocal, Binary: "/usr/local/bin/agy", Enabled: true},
		{ID: "agy-dup", Provider: config.ProviderAgy, Env: config.EnvLocal, Binary: "/usr/local/bin/agy", Enabled: true},
		{ID: "agy", Provider: config.ProviderAgy, Env: config.EnvSudo, User: "h", Binary: "/home/h/.local/bin/agy", Enabled: true},
	}
	got := Deduplicate(in)
	if len(got) != 2 {
		t.Fatalf("got %d targets, want 2: %+v", len(got), got)
	}
	if got[0].ID == got[1].ID {
		t.Fatalf("expected unique IDs after dedup, got %+v", got)
	}
}

func TestScanUnixFindsCodexUnderNVMWithoutPATH(t *testing.T) {
	fs := newFakeFS()
	home := "/home/ivanm"

	fs.dirs[filepath.Join(home, ".nvm/versions/node")] = []string{"v18.20.0", "v22.12.0", "v9.9.0"}
	fs.files[filepath.Join(home, ".nvm/versions/node/v18.20.0/bin/codex")] = "exec"
	fs.files[filepath.Join(home, ".nvm/versions/node/v22.12.0/bin/codex")] = "exec"
	fs.files[filepath.Join(home, ".nvm/versions/node/v9.9.0/bin/codex")] = "exec"

	fs.dirs["/home"] = []string{"ivanm", "h"}
	fs.dirs["/home/h/.nvm/versions/node"] = []string{"v20.11.0"}
	fs.files["/home/h/.nvm/versions/node/v20.11.0/bin/codex"] = "exec"

	opts := Options{
		GOOS:        "linux",
		IsWSL:       true,
		IsWSLSet:    true,
		CurrentUser: "ivanm",
		HomeDir:     home,
		FS:          fs,
		LookPath: func(string) (string, error) {
			return "", os.ErrNotExist
		},
	}

	targets, err := Scan(context.Background(), opts)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}

	byID := map[string]config.TargetConfig{}
	for _, tgt := range targets {
		byID[tgt.ID] = tgt
	}

	localCodex, ok := byID["codex"]
	if !ok {
		t.Fatalf("expected local codex from nvm, got %+v", targets)
	}
	wantLocal := filepath.Join(home, ".nvm/versions/node/v22.12.0/bin/codex")
	if localCodex.Binary != wantLocal {
		t.Fatalf("local codex binary = %q, want %q", localCodex.Binary, wantLocal)
	}

	hCodex, ok := byID["codex-h"]
	if !ok {
		t.Fatalf("expected sudo codex-h from nvm, got %+v", targets)
	}
	wantH := "/home/h/.nvm/versions/node/v20.11.0/bin/codex"
	if hCodex.Binary != wantH || hCodex.Env != config.EnvSudo || hCodex.User != "h" {
		t.Fatalf("unexpected codex-h: %+v", hCodex)
	}
}

func keys(m map[string]config.TargetConfig) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
